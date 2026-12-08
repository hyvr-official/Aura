package webhooks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"aura/internal/compose"
	"aura/internal/containers"
	"aura/internal/repositories"
)

const (
	commandsTimeout   = 30 * time.Minute
	pullWaitLimit     = 10 * time.Minute
	pullRetryInterval = 3 * time.Second
)

type Runner struct {
	store   *Store
	repos   *repositories.Store
	git     *repositories.Git
	compose *compose.Store
	docker  *compose.Docker
	mu      sync.Mutex
	queue   []int64
	busy    bool
	signal  chan struct{}
	once    sync.Once
}

func NewRunner(store *Store, repos *repositories.Store, git *repositories.Git, composes *compose.Store, docker *compose.Docker) *Runner {
	return &Runner{store: store, repos: repos, git: git, compose: composes, docker: docker, signal: make(chan struct{}, 1)}
}

func (r *Runner) Start() {
	r.once.Do(func() {
		go r.work()
	})
}

func (r *Runner) Enqueue(w Webhook, remoteAddr string) (Run, int, error) {
	run, err := r.store.CreateRun(w.ID, remoteAddr)
	if err != nil {
		return run, 0, err
	}
	r.mu.Lock()
	r.queue = append(r.queue, run.ID)
	position := len(r.queue)
	if r.busy {
		position++
	}
	r.mu.Unlock()
	select {
	case r.signal <- struct{}{}:
	default:
	}
	return run, position, nil
}

func (r *Runner) next() (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		r.busy = false
		return 0, false
	}
	id := r.queue[0]
	r.queue = r.queue[1:]
	r.busy = true
	return id, true
}

func (r *Runner) work() {
	for {
		id, ok := r.next()
		if !ok {
			<-r.signal
			continue
		}
		r.process(id)
	}
}

type execution struct {
	runner *Runner
	run    Run
}

func (e *execution) write(text string) {
	e.run.Log += text
	if err := e.runner.store.SaveRunLog(&e.run); err != nil {
		log.Printf("webhook run %d: save log: %v", e.run.ID, err)
	}
}

func (r *Runner) process(id int64) {
	run, err := r.store.GetRun(id)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		log.Printf("webhook run %d: load: %v", id, err)
		return
	}
	if err := r.store.MarkRunning(&run); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("webhook run %d: mark running: %v", id, err)
		}
		return
	}
	e := &execution{runner: r, run: run}
	defer func() {
		if p := recover(); p != nil {
			log.Printf("webhook run %d: panic: %v", id, p)
			e.run.Status = RunFailed
			e.run.Log += fmt.Sprintf("Failed: unexpected error: %v\n", p)
			r.finish(&e.run)
		}
	}()

	w, err := r.store.Get(run.WebhookID)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		e.run.Status = RunFailed
		e.run.Log += "Failed: could not load the webhook: " + err.Error() + "\n"
		r.finish(&e.run)
		return
	}
	tasks, err := r.store.ListTasks(w.ID)
	if err != nil {
		e.run.Status = RunFailed
		e.run.Log += "Failed: could not load the tasks: " + err.Error() + "\n"
		r.finish(&e.run)
		return
	}
	e.write(fmt.Sprintf("Webhook %s triggered%s\n", w.Name, remoteLabel(run.RemoteAddr)))
	if len(tasks) == 0 {
		e.run.Status = RunSuccess
		e.run.Log += "No tasks to run.\n"
		r.finish(&e.run)
		return
	}

	e.run.Status = RunSuccess
	for i, task := range tasks {
		e.write(fmt.Sprintf("\n==> [%d/%d] %s%s\n", i+1, len(tasks), task.TypeLabel(), r.taskTitle(task)))
		output, err := r.execute(task)
		if output = strings.TrimRight(output, "\n"); output != "" {
			e.run.Log += output + "\n"
		}
		if err != nil {
			e.run.Status = RunFailed
			e.run.Log += "Failed: " + err.Error() + "\n"
			if rest := len(tasks) - i - 1; rest > 0 {
				e.run.Log += fmt.Sprintf("\nSkipped the remaining %d task(s).\n", rest)
			}
			break
		}
		e.write("Task finished\n")
	}
	if e.run.Status == RunSuccess {
		e.run.Log += "\nAll tasks finished successfully.\n"
	}
	r.finish(&e.run)
}

func (r *Runner) finish(run *Run) {
	if err := r.store.FinishRun(run); err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("webhook run %d: finish: %v", run.ID, err)
	}
}

func remoteLabel(addr string) string {
	if addr == "" {
		return ""
	}
	return " from " + addr
}

func (r *Runner) taskTitle(t Task) string {
	switch t.Type {
	case TypePull:
		if repo, err := r.repos.Get(t.RepositoryID); err == nil {
			return ": " + repo.Name
		}
	case TypeContainer:
		return ": " + StateLabel(t.State) + " " + t.Container
	case TypeRedeploy:
		return ": " + t.Container
	case TypeImage:
		return ": " + t.Image
	case TypeCompose:
		if p, err := r.compose.Get(t.ComposeID); err == nil {
			return ": " + StateLabel(t.State) + " " + p.Name
		}
	}
	return ""
}

func (r *Runner) execute(t Task) (string, error) {
	switch t.Type {
	case TypeCommands:
		return runCommands(t.Commands)
	case TypePull:
		return r.pull(t.RepositoryID)
	case TypeContainer:
		return changeContainer(t.Container, t.State)
	case TypeRedeploy:
		return redeployContainer(t.Container)
	case TypeImage:
		return pullImage(t.Image)
	case TypeCompose:
		return r.composeState(t)
	}
	return "", fmt.Errorf("unknown task type %q", t.Type)
}

func runCommands(script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-e", "-c", script)
	cmd.Dir = "/"
	if info, err := os.Stat("/root"); err == nil && info.IsDir() {
		cmd.Dir = "/root"
	}
	out, err := cmd.CombinedOutput()
	text := "$ " + strings.TrimSpace(script) + "\n" + string(out)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return text, fmt.Errorf("commands timed out after %s", commandsTimeout)
	}
	if err != nil {
		return text, fmt.Errorf("commands: %v", err)
	}
	return text, nil
}

func (r *Runner) pull(repositoryID int64) (string, error) {
	repo, err := r.repos.Get(repositoryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("the repository of this task no longer exists")
	}
	if err != nil {
		return "", fmt.Errorf("load repository: %w", err)
	}
	var output string
	waited := false
	deadline := time.Now().Add(pullWaitLimit)
	for {
		output, err = r.git.Pull(repo)
		if !errors.Is(err, repositories.ErrBusy) || time.Now().After(deadline) {
			break
		}
		waited = true
		time.Sleep(pullRetryInterval)
	}
	if errors.Is(err, repositories.ErrBusy) {
		return "", fmt.Errorf("another operation on repository %s was still running after waiting %s", repo.Name, pullWaitLimit)
	}
	if serr := r.repos.SaveAction(repo.ID, repositories.ActionPull, output); serr != nil {
		log.Printf("webhook pull %q: save action: %v", repo.Name, serr)
	}
	if waited {
		output = "Waited for another operation on this repository to finish.\n" + output
	}
	return output, err
}

func (r *Runner) composeRoot(p compose.Compose) (string, error) {
	if p.IsFolder() {
		return p.Path, nil
	}
	repo, err := r.repos.Get(p.RepositoryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("the repository of this compose no longer exists")
	}
	if err != nil {
		return "", fmt.Errorf("load repository: %w", err)
	}
	return repo.Path, nil
}

func (r *Runner) composeState(t Task) (string, error) {
	p, err := r.compose.Get(t.ComposeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("the compose of this task no longer exists")
	}
	if err != nil {
		return "", fmt.Errorf("load compose: %w", err)
	}
	root, err := r.composeRoot(p)
	if err != nil {
		return "", err
	}
	folder, found := compose.FindFolder(root, t.ComposeFolder)
	if !found {
		return "", fmt.Errorf("compose file %q was not found in %s", t.ComposeFolder, p.Name)
	}
	var fn func(compose.Compose, compose.Folder) (string, error)
	var action string
	switch t.State {
	case StateUp:
		fn, action = r.docker.Deploy, compose.ActionDeploy
	case StateDown:
		fn, action = r.docker.Down, compose.ActionDown
	default:
		return "", fmt.Errorf("unknown compose action %q", t.State)
	}
	var output string
	waited := false
	deadline := time.Now().Add(pullWaitLimit)
	for {
		output, err = fn(p, folder)
		if !errors.Is(err, compose.ErrBusy) || time.Now().After(deadline) {
			break
		}
		waited = true
		time.Sleep(pullRetryInterval)
	}
	if errors.Is(err, compose.ErrBusy) {
		return "", fmt.Errorf("another operation on compose %s was still running after waiting %s", p.Name, pullWaitLimit)
	}
	if serr := r.compose.SaveAction(p.ID, action, folder.Rel, output); serr != nil {
		log.Printf("webhook compose %q: save action: %v", p.Name, serr)
	}
	if waited {
		output = "Waited for another operation on this compose to finish.\n" + output
	}
	return output, err
}

func changeContainer(name, state string) (string, error) {
	if !containers.ValidID(name) {
		return "", fmt.Errorf("invalid container name %q", name)
	}
	var fn func(string) error
	switch state {
	case StateStart:
		fn = containers.Start
	case StateRestart:
		fn = containers.Restart
	case StateStop:
		fn = containers.Stop
	default:
		return "", fmt.Errorf("unknown container state %q", state)
	}
	text := "$ docker " + state + " " + name + "\n"
	if err := fn(name); err != nil {
		return text, err
	}
	return text, nil
}

func redeployContainer(name string) (string, error) {
	if !containers.ValidID(name) {
		return "", fmt.Errorf("invalid container name %q", name)
	}
	text := "$ redeploy container " + name + "\n"
	if _, err := containers.Redeploy(name); err != nil {
		if errors.Is(err, containers.ErrNotFound) {
			return text, fmt.Errorf("container %s no longer exists", name)
		}
		return text, err
	}
	return text + "Pulled the latest image and recreated the container.\n", nil
}

func pullImage(ref string) (string, error) {
	if !containers.ValidImageRef(ref) {
		return "", fmt.Errorf("invalid image reference %q", ref)
	}
	text := "$ docker pull " + ref + "\n"
	if err := containers.PullImage(ref); err != nil {
		return text, err
	}
	return text + "Pulled the latest version of the image.\n", nil
}

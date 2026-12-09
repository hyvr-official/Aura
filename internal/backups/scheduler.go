package backups

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"aura/internal/timezone"
)

const (
	legacyCronMarker = "# aura-backup"
	maxCatchUp       = 60
)

type Scheduler struct {
	runner *Runner
	once   sync.Once
}

func NewScheduler(runner *Runner) *Scheduler {
	return &Scheduler{runner: runner}
}

func (s *Scheduler) Start() {
	s.once.Do(func() {
		go s.loop()
	})
}

func (s *Scheduler) loop() {
	last := time.Now().Truncate(time.Minute)
	for {
		timer := time.NewTimer(time.Until(last.Add(time.Minute)))
		<-timer.C
		now := time.Now().Truncate(time.Minute)
		if !now.After(last) {
			continue
		}
		for _, at := range dueTimes(last, now) {
			go s.runner.RunAll(TriggerScheduled, at)
		}
		last = now
	}
}

func dueTimes(last, now time.Time) []string {
	start := last.Add(time.Minute)
	if now.Sub(start) >= maxCatchUp*time.Minute {
		start = now.Add(-(maxCatchUp - 1) * time.Minute)
	}
	seen := map[string]bool{}
	var times []string
	for m := start; !m.After(now); m = m.Add(time.Minute) {
		at := timezone.In(m).Format(runTimeLayout)
		if seen[at] {
			continue
		}
		seen[at] = true
		times = append(times, at)
	}
	return times
}

func RemoveLegacyCron() error {
	if _, err := exec.LookPath("crontab"); err != nil {
		return nil
	}
	current, err := readCrontab()
	if err != nil {
		return err
	}
	var lines []string
	removed := false
	for _, line := range strings.Split(strings.TrimRight(current, "\n"), "\n") {
		if strings.Contains(line, legacyCronMarker) {
			removed = true
			continue
		}
		lines = append(lines, line)
	}
	if !removed {
		return nil
	}
	updated := strings.Join(lines, "\n")
	if strings.TrimSpace(updated) != "" {
		updated += "\n"
	} else {
		updated = ""
	}
	cmd := exec.Command("crontab", "-")
	cmd.Stdin = strings.NewReader(updated)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("crontab -: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func readCrontab() (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("crontab", "-l")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "no crontab") {
			return "", nil
		}
		return "", fmt.Errorf("crontab -l: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

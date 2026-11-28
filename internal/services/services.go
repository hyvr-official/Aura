package services

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const UnitDir = "/etc/systemd/system"

const ProtectedName = "aura"

const maxContent = 256 * 1024

var ErrSystemdMissing = errors.New("systemd is not available")

var ErrNotEditable = errors.New("service cannot be edited")

var ErrExists = errors.New("service already exists")

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@-]*$`)

type Service struct {
	Name        string
	Description string
	Load        string
	Active      string
	Sub         string
	UnitState   string
	AutoStart   bool
	CanToggle   bool
	Editable    bool
	Deletable   bool
	Protected   bool
}

func (s Service) Running() bool {
	return s.Active == "active"
}

func (s Service) StateClass() string {
	switch s.Active {
	case "active":
		return "success"
	case "failed":
		return "danger"
	case "activating", "deactivating", "reloading":
		return "warning"
	}
	return "secondary"
}

func ValidName(name string) bool {
	return len(name) <= 100 && namePattern.MatchString(name) && !strings.HasSuffix(name, ".service")
}

func ValidateContent(content string) string {
	switch {
	case strings.TrimSpace(content) == "":
		return "Service file content is required."
	case len(content) > maxContent:
		return "Service file content is too large."
	case strings.ContainsRune(content, 0):
		return "Service file content contains invalid characters."
	}
	return ""
}

func isRoot() bool {
	return os.Geteuid() == 0
}

func command(args ...string) *exec.Cmd {
	if !isRoot() {
		args = append([]string{"sudo", "-n"}, args...)
	}
	return exec.Command(args[0], args[1:]...)
}

func available() error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return ErrSystemdMissing
	}
	return nil
}

func run(args ...string) (string, error) {
	out, err := command(args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %v: %s", strings.Join(args, " "), err, lastLines(string(out), 5))
	}
	return string(out), nil
}

func capture(args ...string) string {
	out, _ := command(args...).CombinedOutput()
	return strings.TrimSpace(string(out))
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

func unitName(name string) string {
	return name + ".service"
}

func unitPath(name string) string {
	return filepath.Join(UnitDir, unitName(name))
}

func regularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func editableState(state string) bool {
	switch state {
	case "masked", "masked-runtime", "generated", "transient", "alias":
		return false
	}
	return true
}

func List() ([]Service, error) {
	if err := available(); err != nil {
		return nil, err
	}
	units, err := run("systemctl", "list-units", "--type=service", "--all", "--no-legend", "--plain", "--no-pager")
	if err != nil {
		return nil, err
	}
	files, err := run("systemctl", "list-unit-files", "--type=service", "--no-legend", "--plain", "--no-pager")
	if err != nil {
		return nil, err
	}
	byName := map[string]*Service{}
	for _, line := range strings.Split(units, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasSuffix(fields[0], ".service") {
			continue
		}
		name := strings.TrimSuffix(fields[0], ".service")
		byName[name] = &Service{
			Name:        name,
			Load:        fields[1],
			Active:      fields[2],
			Sub:         fields[3],
			Description: strings.Join(fields[4:], " "),
		}
	}
	for _, line := range strings.Split(files, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.HasSuffix(fields[0], ".service") {
			continue
		}
		name := strings.TrimSuffix(fields[0], ".service")
		if strings.HasSuffix(name, "@") {
			continue
		}
		svc, ok := byName[name]
		if !ok {
			svc = &Service{Name: name, Load: "loaded", Active: "inactive", Sub: "dead"}
			byName[name] = svc
		}
		svc.UnitState = fields[1]
	}
	list := make([]Service, 0, len(byName))
	for _, svc := range byName {
		if svc.Load == "not-found" {
			continue
		}
		svc.AutoStart = svc.UnitState == "enabled" || svc.UnitState == "enabled-runtime"
		svc.CanToggle = svc.UnitState == "enabled" || svc.UnitState == "disabled"
		svc.Protected = svc.Name == ProtectedName
		svc.Editable = !svc.Protected && svc.Load != "masked" && editableState(svc.UnitState)
		svc.Deletable = !svc.Protected
		list = append(list, *svc)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, nil
}

func Start(name string) error {
	return action("start", name)
}

func Stop(name string) error {
	if name == ProtectedName {
		return ErrNotEditable
	}
	return action("stop", name)
}

func Restart(name string) error {
	return action("restart", name)
}

func Enable(name string) error {
	return action("enable", name)
}

func Disable(name string) error {
	if name == ProtectedName {
		return ErrNotEditable
	}
	return action("disable", name)
}

func action(verb, name string) error {
	if err := available(); err != nil {
		return err
	}
	if !ValidName(name) {
		return fmt.Errorf("invalid service name %q", name)
	}
	_, err := run("systemctl", verb, unitName(name))
	return err
}

func Status(name string) (string, error) {
	if err := available(); err != nil {
		return "", err
	}
	if !ValidName(name) {
		return "", fmt.Errorf("invalid service name %q", name)
	}
	return capture("systemctl", "status", "--no-pager", "-l", unitName(name)), nil
}

func Logs(name string, lines int) (string, error) {
	if err := available(); err != nil {
		return "", err
	}
	if !ValidName(name) {
		return "", fmt.Errorf("invalid service name %q", name)
	}
	if _, err := exec.LookPath("journalctl"); err != nil {
		return "", errors.New("journalctl is not available")
	}
	return capture("journalctl", "-u", unitName(name), "-n", fmt.Sprint(lines), "--no-pager"), nil
}

func writeFile(path string, data []byte) error {
	if isRoot() {
		return os.WriteFile(path, data, 0644)
	}
	cmd := command("tee", path)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = io.Discard
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("write %s: %v: %s", path, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func normalize(content string) []byte {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return []byte(strings.TrimRight(content, "\n") + "\n")
}

func apply(name, content string) error {
	path := unitPath(name)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if _, err := run("rm", "-f", path); err != nil {
			return err
		}
	}
	if err := writeFile(path, normalize(content)); err != nil {
		return err
	}
	_, err := run("systemctl", "daemon-reload")
	return err
}

func Create(name, content string) error {
	if err := available(); err != nil {
		return err
	}
	if !ValidName(name) || ValidateContent(content) != "" {
		return fmt.Errorf("invalid service definition")
	}
	if _, err := os.Lstat(unitPath(name)); err == nil {
		return ErrExists
	}
	if fragment := capture("systemctl", "show", "-p", "FragmentPath", "--value", unitName(name)); strings.HasPrefix(fragment, "/") {
		return ErrExists
	}
	return apply(name, content)
}

func Update(name, content string) error {
	if err := available(); err != nil {
		return err
	}
	if !ValidName(name) || name == ProtectedName || ValidateContent(content) != "" {
		return ErrNotEditable
	}
	if _, err := Load(name); err != nil {
		return err
	}
	return apply(name, content)
}

func Delete(name string) error {
	if err := available(); err != nil {
		return err
	}
	if !ValidName(name) || name == ProtectedName {
		return ErrNotEditable
	}
	paths := removablePaths(name)
	if len(paths) == 0 {
		return ErrNotEditable
	}
	command("systemctl", "disable", "--now", unitName(name)).Run()
	for _, path := range paths {
		if _, err := run("rm", "-rf", path); err != nil {
			return err
		}
	}
	if _, err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	command("systemctl", "reset-failed", unitName(name)).Run()
	return nil
}

func removablePaths(name string) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		if _, err := os.Lstat(path); err != nil {
			return
		}
		seen[path] = true
		paths = append(paths, path)
	}
	add(unitPath(name))
	add(unitPath(name) + ".d")
	fragment := capture("systemctl", "show", "-p", "FragmentPath", "--value", unitName(name))
	for _, dir := range []string{"/etc/systemd/system/", "/lib/systemd/system/", "/usr/lib/systemd/system/"} {
		if fragment == dir+unitName(name) {
			add(fragment)
		}
	}
	return paths
}

func Load(name string) (string, error) {
	if !ValidName(name) || name == ProtectedName {
		return "", ErrNotEditable
	}
	if err := available(); err != nil {
		return "", err
	}
	path := capture("systemctl", "show", "-p", "FragmentPath", "--value", unitName(name))
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "\n") || path == "/dev/null" {
		return "", ErrNotEditable
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

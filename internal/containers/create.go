package containers

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	imagePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/@-]*$`)
	namePattern  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	envPattern   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=`)
)

var RestartPolicies = []string{"no", "always", "unless-stopped", "on-failure"}

type CreateOptions struct {
	Image   string
	Name    string
	Ports   []string
	Env     []string
	Volumes []string
	Restart string
}

func (o CreateOptions) validate() error {
	if !imagePattern.MatchString(o.Image) {
		return errors.New("invalid image")
	}
	if o.Name != "" && !namePattern.MatchString(o.Name) {
		return errors.New("invalid name")
	}
	valid := false
	for _, p := range RestartPolicies {
		if p == o.Restart {
			valid = true
		}
	}
	if !valid {
		return fmt.Errorf("invalid restart policy %q", o.Restart)
	}
	for _, port := range o.Ports {
		if strings.HasPrefix(port, "-") {
			return fmt.Errorf("invalid port %q", port)
		}
	}
	for _, volume := range o.Volumes {
		if strings.HasPrefix(volume, "-") {
			return fmt.Errorf("invalid volume %q", volume)
		}
	}
	for _, env := range o.Env {
		if !envPattern.MatchString(env) {
			return fmt.Errorf("invalid environment variable %q", env)
		}
	}
	return nil
}

func Create(o CreateOptions) (string, error) {
	if err := o.validate(); err != nil {
		return "", err
	}
	args := []string{"run", "-d", "--restart", o.Restart}
	if o.Name != "" {
		args = append(args, "--name", o.Name)
	}
	for _, port := range o.Ports {
		args = append(args, "-p", port)
	}
	for _, env := range o.Env {
		args = append(args, "-e", env)
	}
	for _, volume := range o.Volumes {
		args = append(args, "-v", volume)
	}
	args = append(args, o.Image)
	out, err := run(args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

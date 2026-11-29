package containers

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

const redeployTimeout = 15 * time.Minute

type redeploySpec struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Running bool `json:"Running"`
	} `json:"State"`
	Config struct {
		Image      string            `json:"Image"`
		Hostname   string            `json:"Hostname"`
		User       string            `json:"User"`
		WorkingDir string            `json:"WorkingDir"`
		Env        []string          `json:"Env"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
		Labels     map[string]string `json:"Labels"`
		Tty        bool              `json:"Tty"`
		OpenStdin  bool              `json:"OpenStdin"`
	} `json:"Config"`
	HostConfig struct {
		RestartPolicy RestartPolicy            `json:"RestartPolicy"`
		NetworkMode   string                   `json:"NetworkMode"`
		Privileged    bool                     `json:"Privileged"`
		PortBindings  map[string][]PortBinding `json:"PortBindings"`
	} `json:"HostConfig"`
	Mounts          []Mount `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]struct {
			Aliases []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func Redeploy(id string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), redeployTimeout)
	defer cancel()

	spec, err := inspectSpec(ctx, id)
	if err != nil {
		return "", err
	}
	name := strings.TrimPrefix(spec.Name, "/")

	if _, err := runContext(ctx, "pull", spec.Config.Image); err != nil {
		return name, err
	}

	tmpName := fmt.Sprintf("%s-redeploy-%d", name, time.Now().Unix())
	out, err := runContext(ctx, append([]string{"create"}, createArgs(spec, tmpName)...)...)
	if err != nil {
		return name, err
	}
	newID := strings.TrimSpace(out)

	cleanup := func() {
		if _, err := run("rm", "-f", newID); err != nil {
			log.Printf("redeploy cleanup %s: %v", newID, err)
		}
	}

	for _, network := range extraNetworks(spec) {
		args := []string{"network", "connect"}
		for _, alias := range filterAliases(spec.Networks()[network], spec.ID) {
			args = append(args, "--alias", alias)
		}
		args = append(args, network, newID)
		if _, err := runContext(ctx, args...); err != nil {
			cleanup()
			return name, err
		}
	}

	if spec.State.Running {
		if _, err := runContext(ctx, "stop", spec.ID); err != nil {
			cleanup()
			return name, err
		}
	}
	if _, err := runContext(ctx, "rm", spec.ID); err != nil {
		if spec.State.Running {
			if _, startErr := run("start", spec.ID); startErr != nil {
				log.Printf("redeploy restore %s: %v", spec.ID, startErr)
			}
		}
		cleanup()
		return name, err
	}
	if _, err := runContext(ctx, "rename", newID, name); err != nil {
		return name, err
	}
	if _, err := runContext(ctx, "start", newID); err != nil {
		return name, err
	}
	return name, nil
}

func (s redeploySpec) Networks() map[string][]string {
	networks := map[string][]string{}
	for name, n := range s.NetworkSettings.Networks {
		networks[name] = n.Aliases
	}
	return networks
}

func inspectSpec(ctx context.Context, id string) (*redeploySpec, error) {
	out, err := runContext(ctx, "inspect", "--type", "container", id)
	if err != nil {
		if strings.Contains(err.Error(), "No such") {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var list []redeploySpec
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("parse docker inspect output: %w", err)
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func filterAliases(aliases []string, id string) []string {
	var list []string
	for _, alias := range aliases {
		if alias == shortID(id) || alias == id {
			continue
		}
		list = append(list, alias)
	}
	return list
}

func primaryNetwork(spec *redeploySpec) string {
	mode := spec.HostConfig.NetworkMode
	if mode == "" || mode == "default" {
		return "bridge"
	}
	return mode
}

func extraNetworks(spec *redeploySpec) []string {
	primary := primaryNetwork(spec)
	var list []string
	for name := range spec.NetworkSettings.Networks {
		if name != primary {
			list = append(list, name)
		}
	}
	sort.Strings(list)
	return list
}

func createArgs(spec *redeploySpec, name string) []string {
	args := []string{"--name", name}
	mode := spec.HostConfig.NetworkMode
	sharedNetwork := mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:")

	if spec.Config.Hostname != "" && spec.Config.Hostname != shortID(spec.ID) && !sharedNetwork {
		args = append(args, "--hostname", spec.Config.Hostname)
	}
	if spec.Config.User != "" {
		args = append(args, "--user", spec.Config.User)
	}
	if spec.Config.WorkingDir != "" {
		args = append(args, "--workdir", spec.Config.WorkingDir)
	}
	if spec.Config.Tty {
		args = append(args, "--tty")
	}
	if spec.Config.OpenStdin {
		args = append(args, "--interactive")
	}
	if spec.HostConfig.Privileged {
		args = append(args, "--privileged")
	}
	if policy := restartPolicyArg(spec.HostConfig.RestartPolicy); policy != "" {
		args = append(args, "--restart", policy)
	}
	for _, env := range spec.Config.Env {
		args = append(args, "-e", env)
	}

	labelKeys := make([]string, 0, len(spec.Config.Labels))
	for key := range spec.Config.Labels {
		labelKeys = append(labelKeys, key)
	}
	sort.Strings(labelKeys)
	for _, key := range labelKeys {
		args = append(args, "-l", key+"="+spec.Config.Labels[key])
	}

	portKeys := make([]string, 0, len(spec.HostConfig.PortBindings))
	for key := range spec.HostConfig.PortBindings {
		portKeys = append(portKeys, key)
	}
	sort.Strings(portKeys)
	for _, key := range portKeys {
		for _, binding := range spec.HostConfig.PortBindings[key] {
			publish := key
			switch {
			case binding.HostIP != "":
				publish = binding.HostIP + ":" + binding.HostPort + ":" + key
			case binding.HostPort != "":
				publish = binding.HostPort + ":" + key
			}
			args = append(args, "-p", publish)
		}
	}

	for _, m := range spec.Mounts {
		source := m.Source
		if m.Type == "volume" {
			source = m.Name
		}
		if (m.Type != "volume" && m.Type != "bind") || source == "" {
			continue
		}
		volume := source + ":" + m.Destination
		if !m.RW {
			volume += ":ro"
		}
		args = append(args, "-v", volume)
	}

	if mode != "" && mode != "default" {
		args = append(args, "--network", mode)
		if !sharedNetwork {
			for _, alias := range filterAliases(spec.Networks()[mode], spec.ID) {
				args = append(args, "--network-alias", alias)
			}
		}
	}

	if len(spec.Config.Entrypoint) > 0 {
		args = append(args, "--entrypoint", spec.Config.Entrypoint[0])
	}
	args = append(args, spec.Config.Image)
	if len(spec.Config.Entrypoint) > 1 {
		args = append(args, spec.Config.Entrypoint[1:]...)
	}
	args = append(args, spec.Config.Cmd...)
	return args
}

func restartPolicyArg(policy RestartPolicy) string {
	switch policy.Name {
	case "", "no":
		return ""
	case "on-failure":
		if policy.MaximumRetryCount > 0 {
			return fmt.Sprintf("on-failure:%d", policy.MaximumRetryCount)
		}
		return "on-failure"
	default:
		return policy.Name
	}
}

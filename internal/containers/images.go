package containers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const (
	pullTimeout = 30 * time.Minute
	loadTimeout = 60 * time.Minute
)

type Image struct {
	ID           string   `json:"ID"`
	Repository   string   `json:"Repository"`
	Tag          string   `json:"Tag"`
	Size         string   `json:"Size"`
	CreatedSince string   `json:"CreatedSince"`
	UsedBy       []string `json:"-"`
}

func (i Image) Tagged() bool {
	return i.Repository != "<none>" && i.Tag != "<none>"
}

func (i Image) Ref() string {
	if i.Tagged() {
		return i.Repository + ":" + i.Tag
	}
	return i.ID
}

func (i Image) InUse() bool {
	return len(i.UsedBy) > 0
}

func ValidImageRef(ref string) bool {
	return imagePattern.MatchString(ref)
}

func ListImages() ([]Image, error) {
	out, err := run("images", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	var list []Image
	err = decodeLines(out, func(line []byte) error {
		var img Image
		if err := json.Unmarshal(line, &img); err != nil {
			return fmt.Errorf("parse docker images output: %w", err)
		}
		list = append(list, img)
		return nil
	})
	if err != nil {
		return nil, err
	}
	usage, err := imageUsage()
	if err != nil {
		return nil, err
	}
	for i := range list {
		names := append(usage[list[i].Ref()], usage[list[i].ID]...)
		sort.Strings(names)
		list[i].UsedBy = names
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Repository != list[j].Repository {
			return list[i].Repository < list[j].Repository
		}
		return list[i].Tag < list[j].Tag
	})
	return list, nil
}

func imageUsage() (map[string][]string, error) {
	out, err := run("ps", "-a", "--format", "{{.Names}}\t{{.Image}}")
	if err != nil {
		return nil, err
	}
	usage := map[string][]string{}
	err = decodeLines(out, func(line []byte) error {
		parts := strings.SplitN(string(line), "\t", 2)
		if len(parts) != 2 {
			return nil
		}
		image := strings.TrimSpace(parts[1])
		if !strings.Contains(image, ":") && !strings.Contains(image, "/") && len(image) != 12 {
			image += ":latest"
		}
		usage[image] = append(usage[image], parts[0])
		return nil
	})
	if err != nil {
		return nil, err
	}
	return usage, nil
}

func PullImage(ref string) error {
	if !ValidImageRef(ref) {
		return fmt.Errorf("invalid image reference %q", ref)
	}
	ctx, cancel := context.WithTimeout(context.Background(), pullTimeout)
	defer cancel()
	_, err := runContext(ctx, "pull", ref)
	return err
}

func TagImage(source, target string) error {
	if !ValidImageRef(source) || !ValidImageRef(target) {
		return fmt.Errorf("invalid image reference")
	}
	_, err := run("tag", source, target)
	return err
}

func RemoveImage(ref string) error {
	if !ValidImageRef(ref) {
		return fmt.Errorf("invalid image reference %q", ref)
	}
	_, err := run("rmi", ref)
	return err
}

func ExportImage(ctx context.Context, ref string) (*exec.Cmd, error) {
	if !ValidImageRef(ref) {
		return nil, fmt.Errorf("invalid image reference %q", ref)
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		return nil, ErrDockerMissing
	}
	return exec.CommandContext(ctx, docker, "save", ref), nil
}

func LoadImage(archive io.Reader) (string, error) {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return "", ErrDockerMissing
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, docker, "load")
	cmd.Stdin = archive
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker load: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

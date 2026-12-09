package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"aura/internal/auth"
	"aura/internal/config"
	"aura/internal/database"
)

const usage = "usage: aura [reset-password]"

func Run(cfg *config.Config, args []string) error {
	switch args[0] {
	case "reset-password":
		return resetPassword(cfg)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

func resetPassword(cfg *config.Config) error {
	path, err := databasePath(cfg.DBPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("database not found at %s", path)
		}
		return fmt.Errorf("database: %v", err)
	}

	db, err := database.Open(path)
	if err != nil {
		return fmt.Errorf("database: %v", err)
	}
	defer db.Close()

	reader := bufio.NewReader(os.Stdin)
	password, err := readHidden(reader, "New password: ")
	if err != nil {
		return err
	}
	if password == "" {
		return errors.New("password is required")
	}
	confirm, err := readHidden(reader, "Confirm password: ")
	if err != nil {
		return err
	}
	if password != confirm {
		return errors.New("passwords do not match")
	}

	if err := auth.NewPasswordStore(db).Reset(password); err != nil {
		return fmt.Errorf("could not save password: %v", err)
	}
	if err := auth.NewSessionStore(db).DestroyAll(); err != nil {
		return fmt.Errorf("could not sign out sessions: %v", err)
	}

	fmt.Println("Password updated. All sessions have been signed out.")
	return nil
}

func databasePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("executable path: %v", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("executable path: %v", err)
	}
	return filepath.Join(filepath.Dir(exe), path), nil
}

func readHidden(reader *bufio.Reader, prompt string) (string, error) {
	fmt.Print(prompt)
	hidden := setEcho(false) == nil
	if hidden {
		defer setEcho(true)
	}

	line, err := reader.ReadString('\n')
	if hidden {
		fmt.Println()
	}
	if err != nil && line == "" {
		return "", fmt.Errorf("read password: %v", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func setEcho(on bool) error {
	arg := "-echo"
	if on {
		arg = "echo"
	}
	cmd := exec.Command("stty", arg)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

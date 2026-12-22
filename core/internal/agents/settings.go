package agents

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Settings are the user's choices for this computer's agent, made by
// `fullstacked agent setup`.
type Settings struct {
	// the agent's name, the computer's by default
	Name string `json:"name"`
	// its projects folder; "" before setup
	Folder string `json:"folder"`
	// the harness a new thread takes when none is named
	Harness string `json:"harness"`
}

// ConfigDir holds the settings and the threads: the user's config folder, or
// FULLSTACKED_AGENT_DIR (a volume of a container, tests)
var ConfigDir = func() (string, error) {
	if dir := os.Getenv("FULLSTACKED_AGENT_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "fullstacked", "agent"), nil
}

func ReadSettings() (Settings, error) {
	settings := Settings{}
	err := readConfig("settings.json", &settings)
	if settings.Name == "" {
		settings.Name = computerName()
	}
	return settings, err
}

// SaveSettings creates the projects folder if there is none yet
func SaveSettings(settings Settings) error {
	if settings.Folder != "" {
		if !filepath.IsAbs(settings.Folder) {
			return errors.New("the projects folder must be an absolute path")
		}
		if err := os.MkdirAll(settings.Folder, 0o755); err != nil {
			return err
		}
	}
	return writeConfig("settings.json", settings)
}

func computerName() string {
	name, _ := os.Hostname()
	name = strings.TrimSuffix(name, ".local")
	if name == "" {
		return "agent"
	}
	return name
}

// readConfig leaves value as it is when the file doesn't exist
func readConfig(name string, value any) error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// writeConfig replaces the file whole: a crash leaves the previous one
func writeConfig(name string, value any) error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

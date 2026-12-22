package launcher

import (
	"encoding/json"
	"os"
)

const maxPort = 65535

// Settings remember what worked last time.
type Settings struct {
	Strategy string `json:"strategy"`
	// Port is reused so a Discord left open can reconnect.
	Port int `json:"port"`
}

// Store keeps the settings in a file.
type Store struct{ Path string }

// Load returns empty settings if the file is missing or damaged.
func (s Store) Load() Settings {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return Settings{}
	}
	var settings Settings
	if json.Unmarshal(data, &settings) != nil || settings.Port < 0 || settings.Port > maxPort {
		return Settings{}
	}
	return settings
}

// Save replaces the file.
func (s Store) Save(settings Settings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return os.WriteFile(s.Path, data, 0o600)
}

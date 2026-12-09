package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type restartState struct {
	Version  int                    `json:"version"`
	Attempts map[string][]time.Time `json:"attempts"`
}

var errRestartState = errors.New("restart state is invalid or inaccessible")

// The watchdog runs one poll loop per daemon. Reserving durably before calling
// Docker counts uncertain outcomes, including a process crash during restart.
func reserveAttempt(dir, name string, now time.Time, cooldown time.Duration, limit int) (bool, error) {
	return restartBudget(dir, name, now, cooldown, limit, true)
}

func restartBudget(dir, name string, now time.Time, cooldown time.Duration, limit int, reserve bool) (bool, error) {
	path := filepath.Join(dir, "restarts.json")
	state := restartState{Version: 1, Attempts: make(map[string][]time.Time)}
	switch data, err := os.ReadFile(path); {
	case err == nil:
		state = restartState{}
		if json.Unmarshal(data, &state) != nil || state.Version != 1 || state.Attempts == nil {
			return false, errRestartState
		}
	case !errors.Is(err, os.ErrNotExist):
		return false, errRestartState
	}
	// Retain the newest attempt even beyond one hour for longer cooldowns.
	window := max(time.Hour, cooldown)
	for key, attempts := range state.Attempts {
		if !containerName.MatchString(key) || len(attempts) == 0 {
			return false, errRestartState
		}
		var last time.Time
		for _, attempt := range attempts {
			if attempt.IsZero() || attempt.Before(last) || attempt.After(now) {
				return false, errRestartState
			}
			last = attempt
		}
		for len(attempts) > 0 && now.Sub(attempts[0]) >= window {
			attempts = attempts[1:]
		}
		if len(attempts) == 0 {
			delete(state.Attempts, key)
		} else {
			state.Attempts[key] = attempts
		}
	}
	attempts := state.Attempts[name]
	if len(attempts) > 0 && now.Sub(attempts[len(attempts)-1]) < cooldown {
		return false, nil
	}
	inHour := 0
	for _, attempt := range attempts {
		if now.Sub(attempt) < time.Hour {
			inHour++
		}
	}
	if inHour >= limit {
		return false, nil
	}
	if !reserve {
		return true, nil
	}
	state.Attempts[name] = append(attempts, now.UTC())
	if err := writeState(dir, path, state); err != nil {
		return false, errRestartState
	}
	return true, nil
}

func writeState(dir, path string, state restartState) error {
	file, err := os.CreateTemp(dir, ".restarts-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(state); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

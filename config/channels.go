package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// Channel filter keys in the config file.
const (
	allowedKey = "ALLOWED_CHANNELS"
	mentionKey = "MENTION_CHANNELS"
)

// Path is the config file pigeon-claw reads.
func Path() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pigeon-claw", "config")
}

// ReadChannels reads the channel filters from the config file at path. A
// key the file does not set falls back to the environment, as at startup.
func ReadChannels(path string) (allowed, mention []string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	values := map[string]string{allowedKey: os.Getenv(allowedKey), mentionKey: os.Getenv(mentionKey)}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		key, val, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		key = strings.TrimSpace(key)
		if ok && (key == allowedKey || key == mentionKey) {
			values[key] = strings.TrimSpace(val)
		}
	}
	return splitList(values[allowedKey]), splitList(values[mentionKey]), nil
}

// SetChannels writes the channel filters into the config file at path,
// keeping every other line as it is. A commented-out key ("# KEY=") is
// filled in where it stands; a missing one is appended.
func SetChannels(path string, allowed, mention []string) error {
	return setValues(path, map[string]string{
		allowedKey: strings.Join(allowed, ","),
		mentionKey: strings.Join(mention, ","),
	}, []string{allowedKey, mentionKey})
}

// SetValue writes KEY=value into the config file at path, keeping every
// other line as it is.
func SetValue(path, key, value string) error {
	return setValues(path, map[string]string{key: value}, []string{key})
}

func setValues(path string, values map[string]string, order []string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	for _, k := range order {
		lines = setKey(lines, k, values[k])
	}

	mode := os.FileMode(0600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// setKey sets KEY=value in lines: the first active line wins and later
// duplicates are dropped; failing that, a commented-out line is reused.
func setKey(lines []string, key, value string) []string {
	entry := key + "=" + value
	isKey := func(l string) bool {
		k, _, ok := strings.Cut(strings.TrimSpace(l), "=")
		return ok && strings.TrimSpace(k) == key
	}
	isCommented := func(l string) bool {
		t := strings.TrimSpace(l)
		return strings.HasPrefix(t, "#") && isKey(strings.TrimSpace(strings.TrimPrefix(t, "#")))
	}

	out := make([]string, 0, len(lines)+1)
	done := false
	for _, l := range lines {
		if isKey(l) {
			if !done {
				out = append(out, entry)
				done = true
			}
			continue
		}
		out = append(out, l)
	}
	if done {
		return out
	}
	for i, l := range out {
		if isCommented(l) {
			out[i] = entry
			return out
		}
	}
	return append(out, entry)
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Keys are the settings the config file can hold. Anything else in it is
// left over from an older pigeon-claw and ignored.
var Keys = []string{"DISCORD_TOKEN", "LOG_LEVEL", allowedKey, mentionKey, UsageWarningsKey, LanguageKey}

// UnusedKeys lists the keys set in the config file at path that pigeon-claw
// no longer reads.
func UnusedKeys(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	known := map[string]bool{}
	for _, k := range Keys {
		known[k] = true
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key, _, ok := strings.Cut(line, "="); ok && !known[strings.TrimSpace(key)] {
			out = append(out, strings.TrimSpace(key))
		}
	}
	return out
}

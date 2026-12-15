// Package i18n holds the language of the bot's own messages — menus,
// footers, status, errors — as opposed to the agents' answers, which
// follow the language the user writes in.
//
// Messages are written in English in the code and wrapped in T or F; the
// other languages map that English text to their own. A message missing
// from a language shows in English.
package i18n

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// Language codes.
const (
	English = "en"
	Korean  = "ko"
)

// Language is one the bot's messages can be shown in.
type Language struct {
	Code string
	Name string // in the language itself
}

// Languages lists the supported languages, the default first.
var Languages = []Language{
	{English, "English"},
	{Korean, "한국어"},
}

var catalogs = map[string]map[string]string{
	Korean: ko,
}

var current atomic.Value // string

func init() { current.Store(English) }

// Parse resolves a language name or code ("ko", "korean", "한국어") to its
// code; ok is false for one not supported.
func Parse(name string) (code string, ok bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, l := range Languages {
		if n == l.Code || n == strings.ToLower(l.Name) {
			return l.Code, true
		}
	}
	switch n {
	case "eng", "english", "영어":
		return English, true
	case "kor", "korean", "kr", "한글", "한국말":
		return Korean, true
	}
	return "", false
}

// Set makes code the language of the bot's messages. An unsupported code
// (or "") means English.
func Set(code string) {
	if c, ok := Parse(code); ok {
		current.Store(c)
		return
	}
	current.Store(English)
}

// Current is the code of the language messages are shown in.
func Current() string { return current.Load().(string) }

// Name is the language's own name for code.
func Name(code string) string {
	for _, l := range Languages {
		if l.Code == code {
			return l.Name
		}
	}
	return code
}

// T translates an English message into the current language.
func T(s string) string {
	if cat := catalogs[Current()]; cat != nil {
		if t, ok := cat[s]; ok {
			return t
		}
	}
	return s
}

// F translates an English format string and fills it in. The translation
// takes the same arguments in the same order.
func F(format string, args ...any) string {
	return fmt.Sprintf(T(format), args...)
}

// Is reports whether the current language is code.
func Is(code string) bool { return Current() == code }

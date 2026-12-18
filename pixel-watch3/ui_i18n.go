//go:build linux

package main

import (
	"embed"
	"fmt"
	"strings"
	"sync"
)

// Localisation keys. The renderer and the screens ask for a key. English is the
// reference and, like Italian, lives in ui_strings.go; every other language is a
// file lang/<code>.txt with one "key<TAB>text" per line, read when the language
// is first used. A missing translation falls back to English, a missing key to
// the key itself (visible in screenshots, caught by TestUIStringsComplete).

const defaultLanguage = "en"

type uiLang struct {
	Code string
	Name string // in its own language
}

// uiLanguages are the languages of the watch and of the phone app: those of the
// European Union but Maltese and Irish, then Russian, Chinese and Japanese.
var uiLanguages = []uiLang{
	{"en", "English"}, {"bg", "Български"}, {"cs", "Čeština"}, {"da", "Dansk"}, {"de", "Deutsch"},
	{"et", "Eesti"}, {"el", "Ελληνικά"}, {"es", "Español"}, {"fr", "Français"}, {"hr", "Hrvatski"},
	{"it", "Italiano"}, {"lv", "Latviešu"}, {"lt", "Lietuvių"}, {"hu", "Magyar"}, {"nl", "Nederlands"},
	{"pl", "Polski"}, {"pt", "Português"}, {"ro", "Română"}, {"sk", "Slovenčina"}, {"sl", "Slovenščina"},
	{"fi", "Suomi"}, {"sv", "Svenska"}, {"ru", "Русский"}, {"zh", "中文"}, {"ja", "日本語"},
}

//go:embed lang/*.txt
var langFiles embed.FS

type langTable struct {
	once sync.Once
	m    map[string]string
}

// langTables has one entry per language from the start, so reading it needs no lock.
var langTables = func() map[string]*langTable {
	t := map[string]*langTable{}
	for _, l := range uiLanguages {
		t[l.Code] = &langTable{}
	}
	return t
}()

// stringsFor is the table of a language, nil for one the watch does not have.
func stringsFor(lang string) map[string]string {
	t := langTables[lang]
	if t == nil {
		return nil
	}
	t.once.Do(func() {
		switch lang {
		case "en":
			t.m = stringsEN
		case "it":
			t.m = stringsIT
		default:
			raw, _ := langFiles.ReadFile("lang/" + lang + ".txt")
			t.m, _ = parseLang(string(raw))
		}
	})
	return t.m
}

func parseLang(raw string) (map[string]string, error) {
	m := make(map[string]string, len(stringsEN))
	for n, line := range strings.Split(raw, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		key, text, ok := strings.Cut(line, "\t")
		if _, twice := m[key]; !ok || text == "" || twice {
			return m, fmt.Errorf("line %d: %q", n+1, line)
		}
		m[key] = text
	}
	return m, nil
}

func validLanguage(code string) bool { return langTables[code] != nil }

// tr returns the text for key in lang.
func tr(lang, key string) string {
	if s, ok := stringsFor(lang)[key]; ok {
		return s
	}
	if s, ok := stringsEN[key]; ok {
		return s
	}
	return key
}

// trOr is tr for a key made from data (a category, a manoeuvre): what the
// tables do not know is shown as it came.
func trOr(lang, key, fallback string) string {
	if _, ok := stringsEN[key]; ok {
		return tr(lang, key)
	}
	return fallback
}

// trList is a text that holds a list, such as the names of the months.
func trList(lang, key string) []string { return strings.Split(tr(lang, key), ",") }

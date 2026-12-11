//go:build linux

package main

// Localisation keys. The renderer and the screens ask for a key; the table
// below holds the text per language, so adding a language is a data change.
// A missing translation falls back to English, a missing key to the key itself
// (visible in screenshots, caught by TestI18nTablesComplete).

const defaultLanguage = "en"

type uiLang struct {
	Code string
	Name string // in its own language
}

var uiLanguages = []uiLang{{"en", "English"}, {"it", "Italiano"}}

func validLanguage(code string) bool {
	for _, l := range uiLanguages {
		if l.Code == code {
			return true
		}
	}
	return false
}

// tr returns the text for key in lang.
func tr(lang, key string) string {
	if m, ok := uiStrings[lang]; ok {
		if s, ok := m[key]; ok {
			return s
		}
	}
	if s, ok := uiStrings[defaultLanguage][key]; ok {
		return s
	}
	return key
}

// uiStrings is filled by the per-screen tables (ui_strings.go).
var uiStrings = map[string]map[string]string{"en": {}, "it": {}}

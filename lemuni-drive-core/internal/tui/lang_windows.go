package tui

import (
	"strings"

	"golang.org/x/sys/windows"
)

// systemLang 按 Windows 界面语言判断。
func systemLang() Lang {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err == nil && len(langs) > 0 && !strings.HasPrefix(strings.ToLower(langs[0]), "zh") {
		return LangEN
	}
	return LangZH
}

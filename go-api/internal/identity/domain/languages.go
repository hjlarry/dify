package domain

// Language and timezone pairs retained from api/constants/languages.py.
var languageZones = []struct{ language, zone string }{
	{"en-US", "America/New_York"},
	{"zh-Hans", "Asia/Shanghai"},
	{"zh-Hant", "Asia/Taipei"},
	{"pt-BR", "America/Sao_Paulo"},
	{"es-ES", "Europe/Madrid"},
	{"fr-FR", "Europe/Paris"},
	{"de-DE", "Europe/Berlin"},
	{"ja-JP", "Asia/Tokyo"},
	{"ko-KR", "Asia/Seoul"},
	{"ru-RU", "Europe/Moscow"},
	{"it-IT", "Europe/Rome"},
	{"vi-VN", "Asia/Ho_Chi_Minh"},
	{"ro-RO", "Europe/Bucharest"},
	{"pl-PL", "Europe/Warsaw"},
	{"tr-TR", "Europe/Istanbul"},
	{"th-TH", "Asia/Bangkok"},
	{"id-ID", "Asia/Jakarta"},
	{"ar-TN", "Africa/Tunis"},
	{"nl-NL", "Europe/Amsterdam"},
}

// Language order resolves ties in Accept-Language just as in 1.21.1.
func InterfaceLanguages() []string {
	out := make([]string, len(languageZones))
	for i, entry := range languageZones {
		out[i] = entry.language
	}
	return out
}
func LanguageZone(language string) (string, string) {
	for _, entry := range languageZones {
		if entry.language == language {
			return entry.language, entry.zone
		}
	}
	return languageZones[0].language, languageZones[0].zone
}
func SupportedLanguage(language string) (string, bool) {
	if lang, _ := LanguageZone(language); lang == language {
		return lang, true
	}
	switch language {
	case "az-AZ", "fa-IR", "hi-IN", "lo-LA", "sl-SI", "uk-UA":
		return "en-US", true
	}
	return "", false
}

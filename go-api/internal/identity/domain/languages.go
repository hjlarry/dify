package domain

// Language and timezone pairs retained from api/constants/languages.py.
var languageZones = map[string]string{
	"en-US":   "America/New_York",
	"zh-Hans": "Asia/Shanghai",
	"zh-Hant": "Asia/Taipei",
	"pt-BR":   "America/Sao_Paulo",
	"es-ES":   "Europe/Madrid",
	"fr-FR":   "Europe/Paris",
	"de-DE":   "Europe/Berlin",
	"ja-JP":   "Asia/Tokyo",
	"ko-KR":   "Asia/Seoul",
	"ru-RU":   "Europe/Moscow",
	"it-IT":   "Europe/Rome",
	"vi-VN":   "Asia/Ho_Chi_Minh",
	"ro-RO":   "Europe/Bucharest",
	"pl-PL":   "Europe/Warsaw",
	"tr-TR":   "Europe/Istanbul",
	"th-TH":   "Asia/Bangkok",
	"id-ID":   "Asia/Jakarta",
	"ar-TN":   "Africa/Tunis",
	"nl-NL":   "Europe/Amsterdam",
}

func LanguageZone(language string) (string, string) {
	if zone, ok := languageZones[language]; ok {
		return language, zone
	}
	return "en-US", languageZones["en-US"]
}
func SupportedLanguage(language string) (string, bool) {
	if _, ok := languageZones[language]; ok {
		return language, true
	}
	switch language {
	case "az-AZ", "fa-IR", "hi-IN", "lo-LA", "sl-SI", "uk-UA":
		return "en-US", true
	}
	return "", false
}

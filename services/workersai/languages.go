package workersai

// translationLanguages are the languages the catalogue lists for m2m100, by the code the model takes and in their own names.
var translationLanguages = [][2]string{
	{"en", "English"}, {"zh", "中文"}, {"fr", "Français"}, {"es", "Español"}, {"ar", "العربية"},
	{"ru", "Русский"}, {"de", "Deutsch"}, {"ja", "日本語"}, {"pt", "Português"}, {"hi", "हिन्दी"},
}

// indicLanguages name the targets of the IndicTrans2 models, whose codes join a language and its script.
var indicLanguages = map[string]string{
	"asm_Beng": "Assamese", "awa_Deva": "Awadhi", "ben_Beng": "Bengali", "bho_Deva": "Bhojpuri", "brx_Deva": "Bodo", "doi_Deva": "Dogri", "eng_Latn": "English",
	"gom_Deva": "Konkani", "gon_Deva": "Gondi", "guj_Gujr": "Gujarati", "hin_Deva": "Hindi", "hne_Deva": "Chhattisgarhi", "kan_Knda": "Kannada",
	"kas_Arab": "Kashmiri (Arabic)", "kas_Deva": "Kashmiri (Devanagari)", "kha_Latn": "Khasi", "lus_Latn": "Mizo", "mag_Deva": "Magahi", "mai_Deva": "Maithili",
	"mal_Mlym": "Malayalam", "mar_Deva": "Marathi", "mni_Beng": "Manipuri (Bengali)", "mni_Mtei": "Manipuri (Meitei)", "npi_Deva": "Nepali", "ory_Orya": "Odia",
	"pan_Guru": "Punjabi", "san_Deva": "Sanskrit", "sat_Olck": "Santali", "snd_Arab": "Sindhi (Arabic)", "snd_Deva": "Sindhi (Devanagari)", "tam_Taml": "Tamil",
	"tel_Telu": "Telugu", "urd_Arab": "Urdu", "unr_Deva": "Mundari",
}

// languageName is a target's name, its code where that is not known here.
func languageName(code string) string {
	if name, ok := indicLanguages[code]; ok {
		return name
	}
	return code
}

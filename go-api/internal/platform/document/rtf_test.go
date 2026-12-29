package document

import "testing"

// The cases mirror the 1.21.1 skill management attachment tests.
func TestRTFText(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"{\\rtf1\\ansi Skill Builder\\par reads RTF notes.}", "Skill Builder\nreads RTF notes."},
		{"{\\rtf1\\ansi \\u945? followed}", "α followed"},
		{"{\\rtf1\\ansi\\uc0\\u20320\\u22909!}", "你好!"},
		{"{\\rtf1\\ansi\\uc2\\u945?? followed}", "α followed"},
		{"{\\rtf1\\ansi\\uc2\\u945\\'3f\\'3f followed}", "α followed"},
		{"{\\rtf1\\ansi\\u945\\{ followed}", "α followed"},
		{"{\\rtf1\\ansi\\u945\\tab followed}", "αfollowed"},
		{"{\\rtf1\\ansi\\uc2\\u945??{\\uc0\\u946!}\\u947?? end}", "αβ!γ end"},
		{"{\\rtf1\\ansi\\uc2{\\u945?}\\u946?? end}", "αβ end"},
		{"{\\rtf1\\ansi\\uc2\\u945?\r\n? followed}", "α followed"},
		{"{\\rtf1\\ansi\\uc0\\u-255!}", "！!"},
		{"{\\rtf1\\ansi\\u945\\bin3 abc followed}", "α followed"},
		{"{\\rtf1\\ansi{\\*\\hidden\\uc0 discarded}\\u945? kept}", "α kept"},
		{"{\\rtf1\\u945\\bin2 \xc3\xa9OK}", "αOK"},
		{"{\\rtf1\\u945\\bin2 \xc3\xa9OK{\\*\\hidden \xff}}", "αOK"},
		{"{\\rtf1\\u945\\bin4 \xf0\x9f\x98\x80OK}", "αOK"},
		{"{\\rtf1\\u945\\bin6 \xc3\xa9\xf0\x9f\x98\x80OK}", "αOK"},
		{"{\\rtf1 Caf\xc3\xa9 \xe4\xb8\xad\xe6\x96\x87}", "Café 中文"},
		{"{\\rtf1 Caf\xe9}", "Café"},
		{"{\\rtf1\\ansi caf\\'e9}", "café"},
		{"{\\rtf1\\ansi \\{notes\\} \\\\ path}", "{notes} \\ path"},
		{"{\\rtf1\\ansi \\u-10179?\\u-8704? followed}", "😀 followed"},
		{"{\\rtf1\\ansi \\u55357?\\u56832? followed}", "😀 followed"},
		{"{\\rtf1\\ansi \\u-10179? alone}", "� alone"},
		{"{\\rtf1\\ansi \\u-8704? alone}", "� alone"},
	} {
		text, err := Excerpt(t.Context(), ".rtf", []byte(tc.raw), 20000, 100)
		if err != nil || text != tc.want {
			t.Errorf("RTF %q got %q want %q (%v)", tc.raw, text, tc.want, err)
		}
	}
	text, err := rtfText(t.Context(), []byte(`{\rtf1\ansi \u-10179?\u-8704?tail}`), 1)
	if err != nil || text != "😀\n[TRUNCATED]" {
		t.Fatal(text, err)
	}
}

func TestPDFExcerpt(t *testing.T) {
	text, err := Excerpt(t.Context(), ".pdf", samplePDF(), 8, 100)
	if err != nil || text != "document\n[TRUNCATED]" {
		t.Fatal(text, err)
	}
}

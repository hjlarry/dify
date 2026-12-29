package document

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"testing"
)

func officeFile(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for k, v := range files {
		w, err := z.Create(k)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestOfficeExcerpt(t *testing.T) {
	cases := []struct {
		ext, want string
		files     map[string]string
	}{
		{".docx", "one two\tthree\nfour\nA & B\nFooter", map[string]string{
			"word/document.xml": `<document><p><tabs><tab/></tabs><r><t>one </t></r><r><t>two</t><tab/><t>three</t><br/><t>four</t></r></p><p><r><t>A &amp; B</t></r></p></document>`,
			"word/footer1.xml":  `<footer><p><t>Footer</t></p></footer>`,
		}},
		{".xlsx", "Quarterly & yearly\n42\ninline", map[string]string{
			"xl/sharedStrings.xml":     `<sst><si><t>Quarterly &amp; yearly</t></si></sst>`,
			"xl/worksheets/sheet1.xml": `<sheet><c t="s"><v>0</v></c><c><v>42</v></c><c t="s"><v>44</v></c><c t="inlineStr"><is><t>inline</t></is></c></sheet>`,
		}},
		{".pptx", "Step 2\nStep 1", map[string]string{
			"ppt/presentation.xml":            `<show xmlns:r="r"><sldId id="1" r:id="b"/><sldId r:id="missing"/><sldId r:id="external"/><sldId r:id="a"/></show>`,
			"ppt/_rels/presentation.xml.rels": `<Relationships><Relationship Id="a" Type="type/slide" Target="/ppt/slides/slide1.xml"/><Relationship Id="b" Type="type/slide" Target="slides/./slide2.xml"/><Relationship Id="external" Type="type/slide" Target="slides/unrelated.xml" TargetMode="External"/></Relationships>`,
			"ppt/slides/slide1.xml":           "<slide><t>Step 1</t></slide>",
			"ppt/slides/slide2.xml":           "<slide><t>Step 2</t></slide>",
			"ppt/slides/unrelated.xml":        "<slide><t>Skipped</t></slide>",
		}},
	}
	for _, tc := range cases {
		data := officeFile(t, tc.files)
		for _, limit := range []int{8, 20000} {
			got, err := Excerpt(t.Context(), tc.ext, data, limit, 100)
			if err != nil || got != excerpt(tc.want, limit) {
				t.Fatal(got, err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := Excerpt(ctx, tc.ext, data, 20, 100); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if _, err := Excerpt(t.Context(), ".docx", officeFile(t, map[string]string{"word/document.xml": "<p>"}), 20, 100); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

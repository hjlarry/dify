package adapter_test

import (
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestSpeechDispatch(t *testing.T) {
	who := dispatch()
	type obj = domain.Object
	ctx := t.Context()
	client, d := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		data := c.Body["data"].(obj)
		if c.Tenant != who.Tenant || c.Plugin != who.ID.Plugin || c.Identifier != who.Identifier || c.Body["user_id"] != who.User || data["credentials"].(obj)["api_key"] != who.Credentials["api_key"] || data["provider"] != who.ID.Name || data["model"] != "demo" {
			t.Error("lost model scope")
		}
		switch c.Path {
		case "dispatch/tts/model/voices":
			mock.Send(w, obj{"voices": []obj{{"name": "First", "value": "one"}, {"value": "two"}}})
		case "dispatch/model/schema":
			mock.Send(w, obj{"model_schema": obj{"model_properties": obj{"audio_type": "mp3"}}})
		case "dispatch/tts/invoke":
			if data["content_text"] != "文本" || data["tenant_id"] != who.Tenant || data["model_type"] != "tts" {
				t.Error("bad tts arguments")
			}
			switch data["voice"] {
			case "one":
				mock.Send(w, obj{"result": "5249", "mime_type": "audio/x-wav"})
				mock.Send(w, obj{"result": "46460000000057415645", "mime_type": "wav"})
			case "two":
				mock.Send(w, obj{"result": "494433"})
			default:
				t.Error("unexpected voice")
			}
		case "dispatch/speech2text/invoke":
			if data["file"] != "00ffab" || data["model_type"] != "speech2text" {
				t.Error("bad speech arguments")
			}
			mock.Send(w, obj{"result": "文字"})
		default:
			t.Error(c.Path)
		}
	})
	m := domain.Model{Dispatch: who, Name: "demo", Type: "tts"}
	b, media, err := client.TextToSpeech(ctx, m, "文本", "")
	if err != nil || media != "audio/wav" || string(b) != "RIFF\x00\x00\x00\x00WAVE" {
		t.Fatal(media, b, err)
	}
	b, media, err = client.TextToSpeech(ctx, m, "文本", "two")
	if err != nil || media != "audio/mpeg" || string(b) != "ID3" {
		t.Fatal(media, b, err)
	}
	m.Type = "speech2text"
	text, err := client.SpeechToText(ctx, m, []byte{0, 255, 171})
	if err != nil || text != "文字" {
		t.Fatal(text, err)
	}
	m.Cost = &domain.Cost{Amount: 1}
	if _, err = client.SpeechToText(ctx, m, []byte{1}); !errors.Is(err, domain.ErrSettlement) {
		t.Fatal(err)
	}
	if len(d.Calls()) != 6 {
		t.Fatal(len(d.Calls()))
	}
}

func TestSpeechAudioValidation(t *testing.T) {
	for _, tc := range []struct{ audio, declared, reported, last, want string }{
		{"OggS", "", "", "", "audio/ogg"}, {"fLaC", "flac", "", "", "audio/flac"},
		{"\x1aE\xdf\xa3", "", "webm", "", "audio/webm"}, {"1234ftyp", "", "m4a", "", "audio/mp4"},
		{"\xff\xf1", "", "audio/aac; sample=1", "", "audio/aac"}, {"\xff\xfb", "", "", "", "audio/mpeg"},
		{"OggS", "wav", "", "", ""}, {"fLaC", "", "audio/wav", "", ""}, {"", "", "", "", ""},
		{"xx", "", "image/png", "", ""}, {"xx", "", "mp3", "audio/wav", ""},
		{strings.Repeat("a", 32), "mp3", "", "audio/aac", ""}, {"broken", "", "", "", ""},
	} {
		client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
			if c.Path == "dispatch/model/schema" {
				mock.Send(w, domain.Object{"model_schema": domain.Object{"model_properties": domain.Object{"audio_type": tc.declared}}})
				return
			}
			chunk := domain.Object{"result": hex.EncodeToString([]byte(tc.audio))}
			if tc.reported != "" {
				chunk["mime_type"] = tc.reported
			}
			if tc.audio == "broken" {
				chunk["result"] = "x"
			}
			mock.Send(w, chunk)
			if tc.last != "" {
				mock.Send(w, domain.Object{"result": "61", "mime_type": tc.last})
			}
		})
		data, media, err := client.TextToSpeech(t.Context(), domain.Model{Dispatch: dispatch(), Name: "test", Type: "tts"}, "test", "v")
		if media != tc.want || tc.want == "" && (!errors.Is(err, domain.ErrProtocol) || data != nil) || tc.want != "" && (err != nil || string(data) != tc.audio) {
			t.Fatal(tc, data, media, err)
		}
	}
}

func TestSpeechStreamsValidatedPrefix(t *testing.T) {
	ready := make(chan struct{})
	first := "OggS"
	second := strings.Repeat("a", 28)
	client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "dispatch/model/schema" {
			mock.Send(w, domain.Object{"model_schema": domain.Object{"model": "demo", "model_type": "tts", "model_properties": domain.Object{"audio_type": "ogg"}}})
			return
		}
		if c.Path != "dispatch/tts/invoke" {
			t.Errorf("unexpected %s", c.Path)
			return
		}
		for _, part := range []string{first, second} {
			mock.Send(w, domain.Object{"result": hex.EncodeToString([]byte(part))})
		}
		select {
		case <-r.Context().Done():
			return
		case <-ready:
		}
		mock.Send(w, domain.Object{"result": "03", "mime_type": "audio/ogg"})
	})
	var chunks []string
	err := client.StreamSpeech(t.Context(), domain.Model{Dispatch: dispatch(), Name: "demo", Type: "tts"}, "Hi", "test", func(b []byte, mime string) error {
		if mime != "audio/ogg" {
			t.Fatal(mime)
		}
		chunks = append(chunks, string(b))
		if len(chunks) == 2 {
			close(ready)
		}
		return nil
	})
	if err != nil || len(chunks) != 3 || chunks[0] != first || chunks[1] != second || chunks[2] != "\x03" {
		t.Fatal(chunks, err)
	}
}

package adapter

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *Client) SpeechToText(ctx context.Context, m domain.Model, audio []byte) (string, error) {
	if m.Type != "speech2text" || m.Name == "" || len(audio) == 0 || len(audio) > domain.MaxAudioBytes {
		return "", domain.ErrInvalid
	}
	var reply struct {
		Result *string `json:"result"`
	}
	err := c.meteredCall(ctx, m, func() error {
		data := domain.Object{"model_type": m.Type, "model": m.Name, "file": hex.EncodeToString(audio)}
		if err := c.first(ctx, m.Dispatch, "speech2text/invoke", data, &reply); err != nil {
			return err
		}
		if reply.Result == nil {
			return domain.ErrProtocol
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return *reply.Result, nil
}

func (c *Client) TextToSpeech(ctx context.Context, m domain.Model, text, voice string) ([]byte, string, error) {
	if m.Type != "tts" || m.Name == "" || text == "" {
		return nil, "", domain.ErrInvalid
	}
	if voice == "" {
		var reply struct {
			Voices []struct {
				Value string `json:"value"`
			} `json:"voices"`
		}
		if err := c.first(ctx, m.Dispatch, "tts/model/voices", domain.Object{"model_type": m.Type, "model": m.Name, "language": nil}, &reply); err != nil {
			return nil, "", err
		}
		if len(reply.Voices) == 0 || reply.Voices[0].Value == "" {
			return nil, "", domain.ErrMissing
		}
		voice = reply.Voices[0].Value
	}
	// Older providers omit schema audio metadata. The stream remains authoritative.
	schema, err := c.Schema(ctx, m)
	if err != nil && ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	props, _ := schema["model_properties"].(domain.Object)
	declared, _ := props["audio_type"].(string)
	audio := audioResponse{declared: audioType(declared)}
	data := domain.Object{"model_type": m.Type, "model": m.Name, "tenant_id": m.Tenant, "content_text": text, "voice": voice}
	err = c.meteredCall(ctx, m, func() error {
		if err := c.stream(ctx, m.Dispatch, "tts/invoke", data, audio.appendChunk); err != nil {
			return err
		}
		return audio.inspect()
	})
	if err != nil {
		return nil, "", err
	}
	return audio.data, audio.media, nil
}

type audioResponse struct {
	data                      []byte
	reported, declared, media string
}

func (a *audioResponse) appendChunk(raw json.RawMessage) error {
	var chunk struct {
		Result *string `json:"result"`
		MIME   *string `json:"mime_type"`
	}
	if decode(raw, &chunk) != nil || chunk.Result == nil {
		return domain.ErrProtocol
	}
	if chunk.MIME != nil {
		reported := audioType(*chunk.MIME)
		if reported == "" || a.reported != "" && reported != a.reported || a.media != "" && reported != a.media {
			return domain.ErrProtocol
		}
		a.reported = reported
	}
	if len(*chunk.Result) > 2*(domain.MaxAudioBytes-len(a.data)) {
		return domain.ErrProtocol
	}
	data, err := hex.AppendDecode(a.data, []byte(*chunk.Result))
	if err != nil {
		return domain.ErrProtocol
	}
	a.data = data
	if len(data) >= 32 && a.media == "" {
		return a.inspect()
	}
	return nil
}

// Freeze the MIME after the first 32 bytes, or at EOF for a shorter response.
func (a *audioResponse) inspect() error {
	if len(a.data) == 0 {
		return domain.ErrProtocol
	}
	if a.media != "" {
		return nil
	}
	want := a.reported
	if want == "" {
		want = a.declared
	}
	if detected := audioSignature(a.data); detected != "" {
		if want != "" && want != detected {
			return domain.ErrProtocol
		}
		want = detected
	}
	if want == "" {
		want = "audio/mpeg"
	}
	a.media = want
	return nil
}

func audioType(value string) string {
	value, _, _ = strings.Cut(value, ";")
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "mp3", "audio/mp3", "audio/mpeg":
		return "audio/mpeg"
	case "wav", "wave", "audio/wav", "audio/wave", "audio/x-wav":
		return "audio/wav"
	case "ogg", "oga", "audio/ogg":
		return "audio/ogg"
	case "flac", "audio/flac":
		return "audio/flac"
	case "aac", "audio/aac":
		return "audio/aac"
	case "mp4", "m4a", "audio/mp4":
		return "audio/mp4"
	case "webm", "audio/webm":
		return "audio/webm"
	}
	return ""
}

func audioSignature(data []byte) string {
	switch {
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE":
		return "audio/wav"
	case bytes.HasPrefix(data, []byte("OggS")):
		return "audio/ogg"
	case bytes.HasPrefix(data, []byte("fLaC")):
		return "audio/flac"
	case bytes.HasPrefix(data, []byte("\x1aE\xdf\xa3")):
		return "audio/webm"
	case len(data) >= 8 && string(data[4:8]) == "ftyp":
		return "audio/mp4"
	case len(data) >= 2 && data[0] == 0xff:
		if data[1]&0xf6 == 0xf0 {
			return "audio/aac"
		}
		if data[1]&0xe0 == 0xe0 {
			return "audio/mpeg"
		}
	}
	return ""
}

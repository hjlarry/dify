package transport

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) pluginSpeech(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	text, _ := b["content_text"].(string)
	voice, ok := b["voice"].(string)
	if text == "" || !ok {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	ctx := r.Context()
	out := pluginStream{w}
	model, err := a.pluginModel(ctx, actor, b, "tts")
	if err == nil {
		err = a.Service.Workflows.Providers.Daemon.StreamSpeech(ctx, model, text, voice, func(audio []byte, media string) error {
			for len(audio) > 0 {
				n := min(len(audio), 64<<10)
				if err := out.send(fields{"result": hex.EncodeToString(audio[:n]), "mime_type": media}); err != nil {
					return err
				}
				audio = audio[n:]
			}
			return nil
		})
	}
	if err != nil && ctx.Err() == nil {
		_ = out.frame(nil, "Speech synthesis failed.")
	}
}

// The legacy SDK can encode a hex byte string again in the transport.
// A client sending the daemon's string field directly uses one layer.
func pluginAudio(value string) ([]byte, error) {
	if strings.ContainsAny(value, " \t\r\n\v\f") {
		value = strings.Join(strings.Fields(value), "")
	}
	if len(value) == 0 || len(value) > 4*provider.MaxAudioBytes {
		return nil, provider.ErrInvalid
	}
	audio, err := hex.DecodeString(value)
	if err != nil {
		return nil, provider.ErrInvalid
	}
	if len(audio)%2 == 0 && len(bytes.Trim(audio, "0123456789ABCDEFabcdef")) == 0 {
		n, err := hex.Decode(audio, audio)
		if err != nil {
			return nil, provider.ErrInvalid
		}
		audio = audio[:n]
	}
	if len(audio) > provider.MaxAudioBytes {
		return nil, provider.ErrInvalid
	}
	return audio, nil
}

func (a API) pluginTranscribe(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	raw, _ := b["file"].(string)
	audio, err := pluginAudio(raw)
	if err != nil {
		httpserver.WriteError(w, 400, "invalid_param", "invalid audio")
		return
	}
	ctx := r.Context()
	model, err := a.pluginModel(ctx, actor, b, "speech2text")
	var text string
	if err == nil {
		text, err = a.Service.Workflows.Client.SpeechToText(ctx, model, audio)
	}
	pluginResult(w, fields{"result": text}, err, false)
}

func (a API) pluginModerate(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	text, ok := b["text"].(string)
	if !ok {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	ctx := r.Context()
	model, err := a.pluginModel(ctx, actor, b, "moderation")
	var flagged bool
	if err == nil {
		flagged, err = a.Service.Workflows.Providers.Daemon.Moderate(ctx, model, text)
	}
	pluginResult(w, fields{"result": flagged}, err, false)
}

package domain

import "context"

type Speech interface {
	SpeechToText(ctx context.Context, model Model, audio []byte) (string, error)
	TextToSpeech(ctx context.Context, model Model, text, voice string) (audio []byte, media string, err error)
}

const MaxAudioBytes = 30 << 20

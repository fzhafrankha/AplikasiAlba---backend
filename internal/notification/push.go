package notification

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"
)

type PushMessage struct {
	Title string
	Body  string
	Data  map[string]string
}

// Pusher delivers push notifications and reports tokens the provider says are dead.
type Pusher interface {
	Push(ctx context.Context, tokens []string, m PushMessage) (invalid []string, err error)
}

type FCM struct{ client *messaging.Client }

func NewFCM(ctx context.Context, serviceAccountJSON []byte) (*FCM, error) {
	app, err := firebase.NewApp(ctx, nil, option.WithAuthCredentialsJSON(option.ServiceAccount, serviceAccountJSON))
	if err != nil {
		return nil, fmt.Errorf("firebase app: %w", err)
	}
	client, err := app.Messaging(ctx)
	if err != nil {
		return nil, fmt.Errorf("firebase messaging: %w", err)
	}
	return &FCM{client: client}, nil
}

// fcmMulticastMax is FCM's limit of tokens per multicast request.
const fcmMulticastMax = 500

// Push sends m to tokens in multicast chunks. Dead tokens are returned even when a later chunk
// fails, so callers can still prune them.
func (f *FCM) Push(ctx context.Context, tokens []string, m PushMessage) ([]string, error) {
	var invalid []string
	for chunk := range slices.Chunk(tokens, fcmMulticastMax) {
		resp, err := f.client.SendEachForMulticast(ctx, &messaging.MulticastMessage{
			Tokens:       chunk,
			Notification: &messaging.Notification{Title: m.Title, Body: m.Body},
			Data:         m.Data,
			Android:      &messaging.AndroidConfig{Priority: "high"},
			APNS:         &messaging.APNSConfig{Payload: &messaging.APNSPayload{Aps: &messaging.Aps{Sound: "default"}}},
		})
		if err != nil {
			return invalid, err
		}
		for i, r := range resp.Responses {
			if r.Error != nil && (messaging.IsUnregistered(r.Error) || messaging.IsInvalidArgument(r.Error)) {
				invalid = append(invalid, chunk[i])
			}
		}
	}
	return invalid, nil
}

// LogPusher is used when Firebase is not configured (development).
type LogPusher struct{ L *slog.Logger }

func (l LogPusher) Push(_ context.Context, tokens []string, m PushMessage) ([]string, error) {
	l.L.Debug("DEV PUSH (not sent)", "devices", len(tokens), "title", m.Title)
	return nil, nil
}

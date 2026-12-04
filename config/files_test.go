package config

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/host"
	"github.com/igorrius/ganglion/settings"
	"github.com/igorrius/ganglion/transport/telegram"
	"github.com/igorrius/ganglion/transport/telegram/telegramtest"
	"github.com/samber/do/v2"
)

// host.stats shows the received files' folder beside the database, aged by
// files.keep, and the list passes the janitor's check.
func TestPlacesHoldTheReceivedFilesBesideTheDatabase(t *testing.T) {
	b := agentConfig(t)
	b.Settings.Files.Keep = settings.Duration(72 * time.Hour)
	i := New(context.Background(), b, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	places, err := do.Invoke[[]host.Place](i)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(filepath.Join(filepath.Dir(b.DB), "files"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range places {
		if p.Name == host.PlaceFiles {
			if p.Path != want || p.MaxAge != time.Duration(b.Settings.Files.Keep) {
				t.Fatalf("received files place = %+v, want %s aged %v", p, want, b.Settings.Files.Keep)
			}
			return
		}
	}
	t.Fatalf("no received files place in %+v", places)
}

// The store builds over the database, makes its folder private, and until a
// channel serves files every file is unavailable.
func TestFilesStoreBuildsAndNoChannelServesFiles(t *testing.T) {
	b := agentConfig(t)
	b.Settings.Files = settings.Default().Files
	i := New(context.Background(), b, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	s, err := do.Invoke[*files.Store](i)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(filepath.Dir(b.DB), "files"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("folder %v, %v; want 0700", info, err)
	}
	ctx := context.Background()
	id, err := s.Record(ctx, files.Item{Conv: "c", MsgRef: "1", Channel: "telegram", ChannelRef: "F", Kind: "document", Size: 3})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, "c", id); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("Open = %v, want ErrUnavailable", err)
	}
}

// With the Telegram transport a file Telegram sent is fetched through it and
// kept; a file of another channel stays unavailable.
func TestFilesFetchThroughTelegram(t *testing.T) {
	fake := telegramtest.NewServer(t, "123:tok")
	fake.AddFile("F1", []byte("line one\nline two\n"))
	b := agentConfig(t)
	b.Settings.Files = settings.Default().Files
	b.BotToken, b.BotAPIURL = "123:tok", fake.URL()
	i := New(context.Background(), b, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	s, err := do.Invoke[*files.Store](i)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := s.Record(ctx, files.Item{Conv: "c", MsgRef: "1", Channel: telegram.Name, ChannelRef: "F1", Kind: "document", Size: 18})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.Open(ctx, "c", id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(o.Body)
	_ = o.Body.Close()
	if err != nil || string(got) != "line one\nline two\n" {
		t.Fatalf("bytes = %q, %v", got, err)
	}
	other, err := s.Record(ctx, files.Item{Conv: "c", MsgRef: "2", Channel: "other", ChannelRef: "F1", Kind: "document", Size: 18})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, "c", other); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("another channel's file: %v, want ErrUnavailable", err)
	}
}

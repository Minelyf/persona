package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/db"
)

func (s *Service) claimChannelMessage(id, msg string) (bool, error) {
	admission, err := s.admitChannelMessage(context.Background(), id, channel.Message{ID: msg}, "")
	return admission != nil, err
}

func (m *memStore) HasChannelAdmission(_ context.Context, id, messageID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasChannelAdmissionLocked(id, messageID), nil
}

func (m *memStore) hasChannelAdmissionLocked(id, messageID string) bool {
	for _, r := range m.channelAdmissions {
		if r.Channel == id && r.MessageID == messageID {
			return true
		}
	}
	return false
}

func (m *memStore) InsertChannelAdmission(ctx context.Context, r db.ChannelAdmission, settings map[string]any) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hasChannelAdmissionLocked(r.Channel, r.MessageID) {
		return 0, nil
	}
	if err := m.saveChannelSettingsLocked(ctx, settings); err != nil {
		return 0, err
	}
	if m.channelAdmissions == nil {
		m.channelAdmissions = make(map[int64]db.ChannelAdmission)
	}
	r.Seq, r.State = int64(len(m.channelAdmissions)+1), assistantwire.ChannelAccepted
	m.channelAdmissions[r.Seq] = r
	return r.Seq, nil
}

func (m *memStore) PendingChannelAdmissions(_ context.Context) ([]db.ChannelAdmissionRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.ChannelAdmissionRef
	for _, seq := range slices.Sorted(maps.Keys(m.channelAdmissions)) {
		if r := m.channelAdmissions[seq]; r.State == assistantwire.ChannelAccepted {
			out = append(out, r.ChannelAdmissionRef)
		}
	}
	return out, nil
}

func (m *memStore) ChannelAdmission(_ context.Context, seq int64) (db.ChannelAdmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.channelAdmissions[seq]
	if !ok {
		return db.ChannelAdmission{}, errors.New("no channel receipt")
	}
	return r, nil
}

func (m *memStore) UpdateChannelAdmission(ctx context.Context, r db.ChannelAdmission, settings map[string]any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.channelAdmissions[r.Seq]
	if old.State != assistantwire.ChannelAccepted || old.Revision != r.Revision {
		return false, nil
	}
	if err := m.saveChannelSettingsLocked(ctx, settings); err != nil {
		return false, err
	}
	if r.State != assistantwire.ChannelAccepted {
		r.Payload = nil
	}
	r.Revision++
	m.channelAdmissions[r.Seq] = r
	return true, nil
}

func (m *memStore) CancelChannelAdmissions(ctx context.Context, id string, settings map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.saveChannelSettingsLocked(ctx, settings); err != nil {
		return err
	}
	for seq, r := range m.channelAdmissions {
		if r.Channel != id {
			continue
		}
		if r.State == assistantwire.ChannelAccepted {
			r.State, r.Payload, r.Checkpoint = assistantwire.ChannelFailed, nil, nil
		}
		r.Notice = ""
		r.Revision++
		m.channelAdmissions[seq] = r
	}
	return nil
}

func (m *memStore) ChannelAdmissionNotices(context.Context) ([]db.ChannelAdmissionNotice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.ChannelAdmissionNotice
	for _, seq := range slices.Sorted(maps.Keys(m.channelAdmissions)) {
		if r := m.channelAdmissions[seq]; r.Notice != "" {
			out = append(out, db.ChannelAdmissionNotice{Seq: seq, Channel: r.Channel, ReplyTo: r.MessageID, Text: r.Notice})
		}
	}
	return out, nil
}

func (m *memStore) ClearChannelAdmissionNotice(_ context.Context, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.channelAdmissions[seq]
	r.Notice = ""
	m.channelAdmissions[seq] = r
	return nil
}

func (m *memStore) saveChannelSettingsLocked(ctx context.Context, settings map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.failPut != nil {
		return m.failPut
	}
	next := make(map[string][]byte, len(settings))
	for k, v := range settings {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		next[k] = raw
	}
	if m.vals == nil {
		m.vals = make(map[string][]byte)
	}
	maps.Copy(m.vals, next)
	m.puts += len(next)
	return nil
}

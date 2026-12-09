// Package tgstate 保存 gotd 的更新引擎跨重启需要的东西：账号的更新位置、
// 每个频道的 pts，以及账号见过的所有对象的 access hash。全放在一个 JSON
// 文件里，每秒最多写一次。这样重启后能从停下的地方接着收更新；某个对话
// 在那之后即使再没人说话，也还能编辑其中的消息。
package tgstate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gotd/td/telegram/updates"
)

var errNoState = errors.New("update state does not exist")

type document struct {
	UserID   int64            `json:"userId"`
	Pts      int              `json:"pts"`
	Qts      int              `json:"qts"`
	Date     int              `json:"date"`
	Seq      int              `json:"seq"`
	HasState bool             `json:"hasState"`
	Channels map[string]int   `json:"channels"`
	Chans    map[string]int64 `json:"channelHashes"`
	Users    map[string]int64 `json:"userHashes"`
}

const (
	maxUserHashes = 50000
	maxChanHashes = 20000
)

// State 基于一个 JSON 文件实现 updates.StateStorage、
// updates.ChannelAccessHasher 和 updates.UserAccessHasher。
type State struct {
	path           string
	mu             sync.Mutex
	flushMu        sync.Mutex
	doc            document
	dirty          bool
	flushScheduled bool
	closed         bool
	timer          *time.Timer
}

// Open 加载文件；文件不存在就从空状态开始。
func Open(path string) (*State, error) {
	state := &State{path: path, doc: document{Channels: map[string]int{}, Chans: map[string]int64{}, Users: map[string]int64{}}}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(raw, &state.doc); err != nil {
			return nil, err
		}
		if state.doc.Channels == nil {
			state.doc.Channels = map[string]int{}
		}
		if state.doc.Chans == nil {
			state.doc.Chans = map[string]int64{}
		}
		if state.doc.Users == nil {
			state.doc.Users = map[string]int64{}
		}
	}
	return state, nil
}

// Close 把尚未写入的改动写到磁盘。
func (s *State) Close() error {
	s.mu.Lock()
	s.closed = true
	s.flushScheduled = false
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	return s.flush()
}

// Flush 立即写入尚未写入的改动。
func (s *State) Flush() error {
	return s.flush()
}

func (s *State) markDirty() {
	if s.closed {
		return
	}
	s.dirty = true
	if s.flushScheduled {
		return
	}
	s.flushScheduled = true
	if s.timer == nil {
		s.timer = time.AfterFunc(time.Second, func() {
			s.mu.Lock()
			s.flushScheduled = false
			closed := s.closed
			s.mu.Unlock()
			if !closed {
				_ = s.flush()
			}
		})
	} else {
		s.timer.Reset(time.Second)
	}
}

func (s *State) flush() error {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	snap := s.snapshotLocked()
	s.dirty = false
	s.mu.Unlock()

	encoded, err := json.Marshal(snap)
	if err != nil {
		s.restoreDirty()
		return err
	}
	temporary := s.path + ".tmp"
	if err := os.WriteFile(temporary, encoded, 0o600); err != nil {
		s.restoreDirty()
		return err
	}
	if err := os.Rename(temporary, s.path); err != nil {
		_ = os.Remove(temporary)
		s.restoreDirty()
		return err
	}
	return nil
}

func (s *State) restoreDirty() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirty = true
	if !s.closed {
		s.markDirty()
	}
}

func (s *State) snapshotLocked() document {
	channels := make(map[string]int, len(s.doc.Channels))
	for k, v := range s.doc.Channels {
		channels[k] = v
	}
	chans := make(map[string]int64, len(s.doc.Chans))
	for k, v := range s.doc.Chans {
		chans[k] = v
	}
	users := make(map[string]int64, len(s.doc.Users))
	for k, v := range s.doc.Users {
		users[k] = v
	}
	return document{
		UserID:   s.doc.UserID,
		Pts:      s.doc.Pts,
		Qts:      s.doc.Qts,
		Date:     s.doc.Date,
		Seq:      s.doc.Seq,
		HasState: s.doc.HasState,
		Channels: channels,
		Chans:    chans,
		Users:    users,
	}
}

func evictExcess(m map[string]int64, limit int) {
	if len(m) < limit {
		return
	}
	drop := limit / 10
	if drop < 1 {
		drop = 1
	}
	for k := range m {
		delete(m, k)
		drop--
		if drop == 0 {
			break
		}
	}
}

func key(id int64) string { return strconv.FormatInt(id, 10) }

func (s *State) GetState(ctx context.Context, userID int64) (updates.State, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.doc.HasState || s.doc.UserID != userID {
		return updates.State{}, false, nil
	}
	return updates.State{Pts: s.doc.Pts, Qts: s.doc.Qts, Date: s.doc.Date, Seq: s.doc.Seq}, true, nil
}

func (s *State) SetState(ctx context.Context, userID int64, state updates.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.doc.UserID, s.doc.HasState = userID, true
	s.doc.Pts, s.doc.Qts, s.doc.Date, s.doc.Seq = state.Pts, state.Qts, state.Date, state.Seq
	s.doc.Channels = map[string]int{}
	s.markDirty()
	return nil
}

func (s *State) setField(userID int64, set func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.doc.HasState || s.doc.UserID != userID {
		return errNoState
	}
	set()
	s.markDirty()
	return nil
}

func (s *State) SetPts(ctx context.Context, userID int64, pts int) error {
	return s.setField(userID, func() { s.doc.Pts = pts })
}
func (s *State) SetQts(ctx context.Context, userID int64, qts int) error {
	return s.setField(userID, func() { s.doc.Qts = qts })
}
func (s *State) SetDate(ctx context.Context, userID int64, date int) error {
	return s.setField(userID, func() { s.doc.Date = date })
}
func (s *State) SetSeq(ctx context.Context, userID int64, seq int) error {
	return s.setField(userID, func() { s.doc.Seq = seq })
}
func (s *State) SetDateSeq(ctx context.Context, userID int64, date, seq int) error {
	return s.setField(userID, func() { s.doc.Date, s.doc.Seq = date, seq })
}

func (s *State) GetChannelPts(ctx context.Context, userID, channelID int64) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.doc.UserID != userID {
		return 0, false, nil
	}
	pts, ok := s.doc.Channels[key(channelID)]
	return pts, ok, nil
}

func (s *State) SetChannelPts(ctx context.Context, userID, channelID int64, pts int) error {
	return s.setField(userID, func() { s.doc.Channels[key(channelID)] = pts })
}

func (s *State) ForEachChannels(ctx context.Context, userID int64, visit func(ctx context.Context, channelID int64, pts int) error) error {
	s.mu.Lock()
	type entry struct {
		id  int64
		pts int
	}
	var entries []entry
	if s.doc.UserID == userID {
		for id, pts := range s.doc.Channels {
			parsed, err := strconv.ParseInt(id, 10, 64)
			if err == nil {
				entries = append(entries, entry{parsed, pts})
			}
		}
	}
	s.mu.Unlock()
	sort.Slice(entries, func(a, b int) bool { return entries[a].id < entries[b].id })
	for _, item := range entries {
		if err := visit(ctx, item.id, item.pts); err != nil {
			return err
		}
	}
	return nil
}

func (s *State) SetChannelAccessHash(ctx context.Context, userID, channelID, accessHash int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(channelID)
	if old, ok := s.doc.Chans[k]; !ok || old != accessHash {
		if !ok {
			evictExcess(s.doc.Chans, maxChanHashes)
		}
		s.doc.Chans[k] = accessHash
		s.markDirty()
	}
	return nil
}

func (s *State) GetChannelAccessHash(ctx context.Context, userID, channelID int64) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash, ok := s.doc.Chans[key(channelID)]
	return hash, ok, nil
}

func (s *State) SetUserAccessHash(ctx context.Context, userID, targetUserID, accessHash int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(targetUserID)
	if old, ok := s.doc.Users[k]; !ok || old != accessHash {
		if !ok {
			evictExcess(s.doc.Users, maxUserHashes)
		}
		s.doc.Users[k] = accessHash
		s.markDirty()
	}
	return nil
}

func (s *State) GetUserAccessHash(ctx context.Context, userID, targetUserID int64) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash, ok := s.doc.Users[key(targetUserID)]
	return hash, ok, nil
}

// Dir 返回文件所在的目录。
func (s *State) Dir() string { return filepath.Dir(s.path) }

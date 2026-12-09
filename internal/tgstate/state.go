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
	"sync"
	"time"

	"github.com/gotd/td/telegram/updates"
)

var errNoState = errors.New("update state does not exist")

type cursorDocument struct {
	UserID   int64         `json:"userId"`
	Pts      int           `json:"pts"`
	Qts      int           `json:"qts"`
	Date     int           `json:"date"`
	Seq      int           `json:"seq"`
	HasState bool          `json:"hasState"`
	Channels map[int64]int `json:"channels"`
}

type hashDocument struct {
	Chans map[int64]int64 `json:"channelHashes"`
	Users map[int64]int64 `json:"userHashes"`
}

// legacyDocument 兼容旧版单文件 updates.json（游标与 hash 混存）。
type legacyDocument struct {
	cursorDocument
	Chans map[int64]int64 `json:"channelHashes,omitempty"`
	Users map[int64]int64 `json:"userHashes,omitempty"`
}

const (
	maxUserHashes       = 50000
	maxChanHashes       = 20000
	cursorFlushInterval = 3 * time.Second
	hashFlushInterval   = 30 * time.Second
)

// State 基于两个独立 JSON 文件（高频游标 + 低频 access hash）实现
// updates.StateStorage、updates.ChannelAccessHasher 和 updates.UserAccessHasher。
type State struct {
	path           string
	hashPath       string
	mu             sync.RWMutex
	cursorFlushMu  sync.Mutex
	hashFlushMu    sync.Mutex
	cursor         cursorDocument
	hashes         hashDocument
	cursorDirty    bool
	hashDirty      bool
	cursorSched    bool
	hashSched      bool
	closed         bool
	cursorTimer    *time.Timer
	hashTimer      *time.Timer
}

// Open 加载文件；文件不存在就从空状态开始。
// 自动兼容旧版将 access hash 存放在主 updates.json 中的格式。
func Open(path string) (*State, error) {
	state := &State{
		path:     path,
		hashPath: path + ".hashes",
		cursor:   cursorDocument{Channels: map[int64]int{}},
		hashes:   hashDocument{Chans: map[int64]int64{}, Users: map[int64]int64{}},
	}
	var legacyHashes bool
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var legacy legacyDocument
		if err := json.Unmarshal(raw, &legacy); err != nil {
			return nil, err
		}
		state.cursor = legacy.cursorDocument
		if state.cursor.Channels == nil {
			state.cursor.Channels = map[int64]int{}
		}
		if len(legacy.Chans) > 0 {
			state.hashes.Chans = legacy.Chans
			legacyHashes = true
		}
		if len(legacy.Users) > 0 {
			state.hashes.Users = legacy.Users
			legacyHashes = true
		}
	}

	hashRaw, err := os.ReadFile(state.hashPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if legacyHashes {
			state.hashDirty = true
		}
	case err != nil:
		return nil, err
	default:
		var hd hashDocument
		if err := json.Unmarshal(hashRaw, &hd); err != nil {
			return nil, err
		}
		for k, v := range hd.Chans {
			state.hashes.Chans[k] = v
		}
		for k, v := range hd.Users {
			state.hashes.Users[k] = v
		}
	}
	return state, nil
}

// Close 把尚未写入的改动写到磁盘。
func (s *State) Close() error {
	s.mu.Lock()
	s.closed = true
	s.cursorSched = false
	s.hashSched = false
	if s.cursorTimer != nil {
		s.cursorTimer.Stop()
	}
	if s.hashTimer != nil {
		s.hashTimer.Stop()
	}
	s.mu.Unlock()
	return errors.Join(s.flushCursor(), s.flushHashes())
}

// Flush 立即写入尚未写入的改动。
func (s *State) Flush() error {
	return errors.Join(s.flushCursor(), s.flushHashes())
}

func (s *State) markCursorDirty() {
	if s.closed {
		return
	}
	s.cursorDirty = true
	if s.cursorSched {
		return
	}
	s.cursorSched = true
	if s.cursorTimer == nil {
		s.cursorTimer = time.AfterFunc(cursorFlushInterval, func() {
			s.mu.Lock()
			s.cursorSched = false
			closed := s.closed
			s.mu.Unlock()
			if !closed {
				_ = s.flushCursor()
			}
		})
	} else {
		s.cursorTimer.Reset(cursorFlushInterval)
	}
}

func (s *State) markHashDirty() {
	if s.closed {
		return
	}
	s.hashDirty = true
	if s.hashSched {
		return
	}
	s.hashSched = true
	if s.hashTimer == nil {
		s.hashTimer = time.AfterFunc(hashFlushInterval, func() {
			s.mu.Lock()
			s.hashSched = false
			closed := s.closed
			s.mu.Unlock()
			if !closed {
				_ = s.flushHashes()
			}
		})
	} else {
		s.hashTimer.Reset(hashFlushInterval)
	}
}

func writeAtomicSync(path string, encoded []byte) error {
	temporary := path + ".tmp"
	f, err := os.OpenFile(temporary, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func (s *State) flushCursor() error {
	s.cursorFlushMu.Lock()
	defer s.cursorFlushMu.Unlock()

	s.mu.Lock()
	if !s.cursorDirty {
		s.mu.Unlock()
		return nil
	}
	snap := s.snapshotCursorLocked()
	s.cursorDirty = false
	s.mu.Unlock()

	encoded, err := json.Marshal(snap)
	if err != nil {
		s.restoreCursorDirty()
		return err
	}
	if err := writeAtomicSync(s.path, encoded); err != nil {
		s.restoreCursorDirty()
		return err
	}
	return nil
}

func (s *State) flushHashes() error {
	s.hashFlushMu.Lock()
	defer s.hashFlushMu.Unlock()

	s.mu.Lock()
	if !s.hashDirty {
		s.mu.Unlock()
		return nil
	}
	snap := s.snapshotHashesLocked()
	s.hashDirty = false
	s.mu.Unlock()

	encoded, err := json.Marshal(snap)
	if err != nil {
		s.restoreHashDirty()
		return err
	}
	if err := writeAtomicSync(s.hashPath, encoded); err != nil {
		s.restoreHashDirty()
		return err
	}
	return nil
}

func (s *State) restoreCursorDirty() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursorDirty = true
	if !s.closed {
		s.markCursorDirty()
	}
}

func (s *State) restoreHashDirty() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hashDirty = true
	if !s.closed {
		s.markHashDirty()
	}
}

func (s *State) snapshotCursorLocked() cursorDocument {
	channels := make(map[int64]int, len(s.cursor.Channels))
	for k, v := range s.cursor.Channels {
		channels[k] = v
	}
	return cursorDocument{
		UserID:   s.cursor.UserID,
		Pts:      s.cursor.Pts,
		Qts:      s.cursor.Qts,
		Date:     s.cursor.Date,
		Seq:      s.cursor.Seq,
		HasState: s.cursor.HasState,
		Channels: channels,
	}
}

func (s *State) snapshotHashesLocked() hashDocument {
	chans := make(map[int64]int64, len(s.hashes.Chans))
	for k, v := range s.hashes.Chans {
		chans[k] = v
	}
	users := make(map[int64]int64, len(s.hashes.Users))
	for k, v := range s.hashes.Users {
		users[k] = v
	}
	return hashDocument{
		Chans: chans,
		Users: users,
	}
}

func evictExcess(m map[int64]int64, limit int) {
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

func (s *State) GetState(ctx context.Context, userID int64) (updates.State, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.cursor.HasState || s.cursor.UserID != userID {
		return updates.State{}, false, nil
	}
	return updates.State{Pts: s.cursor.Pts, Qts: s.cursor.Qts, Date: s.cursor.Date, Seq: s.cursor.Seq}, true, nil
}

func (s *State) SetState(ctx context.Context, userID int64, state updates.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursor.UserID, s.cursor.HasState = userID, true
	s.cursor.Pts, s.cursor.Qts, s.cursor.Date, s.cursor.Seq = state.Pts, state.Qts, state.Date, state.Seq
	s.cursor.Channels = map[int64]int{}
	s.markCursorDirty()
	return nil
}

func (s *State) setField(userID int64, set func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.cursor.HasState || s.cursor.UserID != userID {
		return errNoState
	}
	set()
	s.markCursorDirty()
	return nil
}

func (s *State) SetPts(ctx context.Context, userID int64, pts int) error {
	return s.setField(userID, func() { s.cursor.Pts = pts })
}
func (s *State) SetQts(ctx context.Context, userID int64, qts int) error {
	return s.setField(userID, func() { s.cursor.Qts = qts })
}
func (s *State) SetDate(ctx context.Context, userID int64, date int) error {
	return s.setField(userID, func() { s.cursor.Date = date })
}
func (s *State) SetSeq(ctx context.Context, userID int64, seq int) error {
	return s.setField(userID, func() { s.cursor.Seq = seq })
}
func (s *State) SetDateSeq(ctx context.Context, userID int64, date, seq int) error {
	return s.setField(userID, func() { s.cursor.Date, s.cursor.Seq = date, seq })
}

func (s *State) GetChannelPts(ctx context.Context, userID, channelID int64) (int, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cursor.UserID != userID {
		return 0, false, nil
	}
	pts, ok := s.cursor.Channels[channelID]
	return pts, ok, nil
}

func (s *State) SetChannelPts(ctx context.Context, userID, channelID int64, pts int) error {
	return s.setField(userID, func() { s.cursor.Channels[channelID] = pts })
}

func (s *State) ForEachChannels(ctx context.Context, userID int64, visit func(ctx context.Context, channelID int64, pts int) error) error {
	s.mu.RLock()
	type entry struct {
		id  int64
		pts int
	}
	var entries []entry
	if s.cursor.UserID == userID {
		entries = make([]entry, 0, len(s.cursor.Channels))
		for id, pts := range s.cursor.Channels {
			entries = append(entries, entry{id, pts})
		}
	}
	s.mu.RUnlock()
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
	if old, ok := s.hashes.Chans[channelID]; !ok || old != accessHash {
		if !ok {
			evictExcess(s.hashes.Chans, maxChanHashes)
		}
		s.hashes.Chans[channelID] = accessHash
		s.markHashDirty()
	}
	return nil
}

func (s *State) GetChannelAccessHash(ctx context.Context, userID, channelID int64) (int64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hash, ok := s.hashes.Chans[channelID]
	return hash, ok, nil
}

func (s *State) SetUserAccessHash(ctx context.Context, userID, targetUserID, accessHash int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.hashes.Users[targetUserID]; !ok || old != accessHash {
		if !ok {
			evictExcess(s.hashes.Users, maxUserHashes)
		}
		s.hashes.Users[targetUserID] = accessHash
		s.markHashDirty()
	}
	return nil
}

func (s *State) GetUserAccessHash(ctx context.Context, userID, targetUserID int64) (int64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hash, ok := s.hashes.Users[targetUserID]
	return hash, ok, nil
}

// Dir 返回文件所在的目录。
func (s *State) Dir() string { return filepath.Dir(s.path) }

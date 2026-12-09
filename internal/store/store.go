// Package store 是持久化层：每类命令一个 JSON 文件，原子写入，
// 用互斥锁保护。不用数据库。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Store 在磁盘上保存一个类型为 T 的 JSON 文档。
type Store[T any] struct {
	path     string
	defaults func() T
	mu       sync.RWMutex
	raw      []byte
}

// New 创建一个 store。defaults 生成文件不存在或为空时所代表的文档；
// 每次调用都必须返回一个新值。
func New[T any](path string, defaults func() T) *Store[T] {
	return &Store[T]{path: path, defaults: defaults}
}

// Path 是文档所在的路径。
func (s *Store[T]) Path() string { return s.path }

func (s *Store[T]) loadLocked() ([]byte, error) {
	if s.raw != nil {
		return s.raw, nil
	}
	value := s.defaults()
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	case len(raw) > 0:
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("%s: %w", s.path, err)
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	s.raw = encoded
	return s.raw, nil
}

// Read 返回文档的一份副本。
func (s *Store[T]) Read() (T, error) {
	s.mu.RLock()
	raw := s.raw
	s.mu.RUnlock()

	if raw == nil {
		s.mu.Lock()
		var err error
		raw, err = s.loadLocked()
		s.mu.Unlock()
		if err != nil {
			var zero T
			return zero, err
		}
	}

	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

// Update 用 mutate 修改文档再写回。mutate 返回错误时，文件保持不动。
func (s *Store[T]) Update(mutate func(value *T) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.loadLocked()
	if err != nil {
		return err
	}
	var working T
	if err := json.Unmarshal(raw, &working); err != nil {
		return err
	}
	if err := mutate(&working); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(working, "", " ")
	if err != nil {
		return err
	}
	if err := writeAtomicBytes(s.path, encoded); err != nil {
		return err
	}
	s.raw = encoded
	return nil
}

func writeAtomic(path string, value any) error {
	encoded, err := json.MarshalIndent(value, "", " ")
	if err != nil {
		return err
	}
	return writeAtomicBytes(path, encoded)
}

func writeAtomicBytes(path string, encoded []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	cleanup := func() { temporary.Close(); os.Remove(name) }
	if err := temporary.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	buf := make([]byte, len(encoded)+1)
	copy(buf, encoded)
	buf[len(encoded)] = '\n'
	if _, err := temporary.Write(buf); err != nil {
		cleanup()
		return err
	}
	if err := temporary.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temporary.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

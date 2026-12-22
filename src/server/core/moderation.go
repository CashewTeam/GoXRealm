package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"vrmlanserver/src/shared/moderation"
)

const MaxPolicyBytes = 1 << 20

func ReadNamePolicy(path string) ([]byte, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxPolicyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPolicyBytes {
		return nil, errors.New("词库文件超过 1 MiB")
	}
	if len(data) == 0 {
		return nil, errors.New("词库文件为空")
	}
	return data, nil
}

func DecodeNamePolicy(data []byte) (moderation.Lists, error) {
	var lists moderation.Lists
	d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	d.DisallowUnknownFields()
	if !utf8.Valid(data) || d.Decode(&lists) != nil || d.Decode(new(any)) != io.EOF || lists.Blacklist == nil || lists.Whitelist == nil {
		return lists, errors.New("请提供有效 UTF-8 JSON，包含 blacklist 和 whitelist 两个字符串数组")
	}
	return lists, nil
}

func parseNamePolicy(data []byte) (*moderation.Rules, error) {
	lists, err := DecodeNamePolicy(data)
	if err != nil {
		return nil, err
	}
	return moderation.Compile(lists)
}

// ValidateOfflineName applies the same policy to edits while the server is stopped.
func ValidateOfflineName(path string, kind moderation.Kind, name string) error {
	policy := namePolicy{path: path}
	if _, err := policy.reload(); err != nil {
		return err
	}
	return policy.active.Load().Validate(kind, name)
}

func SaveNamePolicy(path string, lists moderation.Lists) error {
	data, err := json.MarshalIndent(lists, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > MaxPolicyBytes {
		return errors.New("词库文件超过 1 MiB")
	}
	if _, err = parseNamePolicy(data); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".moderation-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

type namePolicy struct {
	mu     sync.Mutex
	path   string
	active atomic.Pointer[moderation.Rules]
	last   []byte
}

func (p *namePolicy) reload() (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.path == "" {
		return false, nil
	}
	data, err := ReadNamePolicy(p.path)
	if err != nil {
		return false, err
	}
	if data == nil && p.last != nil {
		return false, errors.New("词库文件已移除，保留上次规则。清空请保存两个空数组")
	}
	if bytes.Equal(p.last, data) {
		return false, nil
	}
	next, err := parseNamePolicy(data)
	if err != nil {
		return false, err
	}
	p.active.Store(next)
	p.last = data
	return true, nil
}

func (s *Server) watchNamePolicy(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var previous string
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			changed, err := s.policy.reload()
			if err != nil {
				if previous != err.Error() {
					s.events.Publish(LevelWarn, "moderation", "词库更新失败，继续使用原规则："+err.Error())
				}
				previous = err.Error()
				continue
			}
			if changed || previous != "" {
				s.events.Publish(LevelInfo, "moderation", "名称审核词库已生效")
			}
			previous = ""
		}
	}
}

func (s *Server) checkName(kind moderation.Kind, name string) error {
	if err := s.policy.active.Load().Validate(kind, name); err != nil {
		s.events.Publish(LevelWarn, "moderation", fmt.Sprintf("名称审核未通过 (%s)", kind))
		return err
	}
	return nil
}

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// session 是 Orca 登记的一个工作区里的终端和会话情况。
type session struct {
	live     int
	agents   []Agent
	activity time.Time
	unsure   string // 非空表示有读不到的信息，不能当成“没有会话”
}

// sessions 按规范化后的目录索引。
type sessions map[string]session

func normPath(p string) string {
	return strings.ToLower(filepath.ToSlash(filepath.Clean(p)))
}

// parseSessions 解析 `orca worktree ps --json`。字段全部用指针：
// 缺字段、为 null 时记成“无法确认”，不会读成 0。
func parseSessions(raw string) (sessions, error) {
	var ps struct {
		OK     *bool `json:"ok"`
		Result struct {
			Truncated *bool `json:"truncated"`
			Worktrees *[]struct {
				Path         *string `json:"path"`
				Live         *int    `json:"liveTerminalCount"`
				Unverifiable *int    `json:"unverifiableTerminalCount"`
				Activity     *int64  `json:"lastActivityAt"`
				Agents       *[]struct {
					State   *string `json:"state"`
					Updated *int64  `json:"updatedAt"`
				} `json:"agents"`
			} `json:"worktrees"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &ps); err != nil {
		return nil, fmt.Errorf("orca worktree ps: %w", err)
	}
	if ps.OK == nil || !*ps.OK || ps.Result.Worktrees == nil {
		return nil, errors.New("orca worktree ps 没有返回可用的结果")
	}
	// 清单不完整时，同一个目录的其他登记可能没列出来，所以全部算无法确认。
	all := ""
	if ps.Result.Truncated == nil || *ps.Result.Truncated {
		all = "Orca 的清单不完整"
	}
	out := sessions{}
	for _, w := range *ps.Result.Worktrees {
		if w.Path == nil || *w.Path == "" {
			all = "Orca 的清单里有读不到目录的登记"
			continue
		}
		// 同一个目录可能有多条登记，合并到一起。
		s := out[normPath(*w.Path)]
		miss := func(bad bool, what string) {
			if bad && s.unsure == "" {
				s.unsure = "读不到" + what
			}
		}
		seen := func(ms *int64) {
			if ms == nil || *ms <= 0 {
				miss(true, "最近活动时间")
			} else if t := time.UnixMilli(*ms); t.After(s.activity) {
				s.activity = t
			}
		}
		for _, n := range []*int{w.Live, w.Unverifiable} {
			if n == nil || *n < 0 {
				miss(true, "终端数")
			} else {
				s.live += *n
			}
		}
		seen(w.Activity)
		if w.Agents == nil {
			miss(true, "会话")
		} else {
			for _, a := range *w.Agents {
				if a.State == nil || *a.State == "" {
					miss(true, "会话状态")
				} else {
					s.agents = append(s.agents, Agent{*a.State})
				}
				seen(a.Updated)
			}
		}
		out[normPath(*w.Path)] = s
	}
	if all != "" {
		for k, s := range out {
			s.unsure = all
			out[k] = s
		}
	}
	return out, nil
}

func loadSessions() (sessions, error) {
	raw, err := cmd("orca", "worktree", "ps", "--limit", "1000", "--json")
	if err != nil {
		return nil, err
	}
	return parseSessions(raw)
}

// fill 把会话情况填进工作区。没有登记的 Known 为 false，会被保留。
func (ss sessions) fill(w *Worktree) {
	s, ok := ss[normPath(w.Path)]
	w.Known, w.Live, w.Agents, w.Activity, w.Unsure = ok, s.live, s.agents, s.activity, s.unsure
}

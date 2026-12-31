package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"time"
	"yingtian/bridge/internal/downstream"
	"yingtian/bridge/internal/rolememory"
)

// Only reached from the local management pipe. No remote verb accepts a
// preset, OAuth grant, local path, role list or contact directory.
type quickArgs struct {
	Project, Selection, Pin, Query, URL, AccessToken string
}

// Keep the host's applied SCM rules independent of the engine's slice so
// an in-place change cannot silently pass the comparison on first refresh.
func snapshotQuickSCM(services []downstream.Service) []downstream.Service {
	for i, s := range services {
		if s.ID == downstream.QuickSCMID {
			services = slices.Clone(services)
			s.Rules = slices.Clone(s.Rules)
			for j, rule := range s.Rules {
				s.Rules[j].Params = slices.Clone(rule.Params)
				s.Rules[j].Fixed = maps.Clone(rule.Fixed)
			}
			services[i] = s
			break
		}
	}
	return services
}

// The management lock serializes the entire check and update with configure
// and stop. No caller-provided service, policy, or project is accepted.
func (h *host) updateSCMTokenLocked(raw json.RawMessage) error {
	var a struct {
		URL         string `json:"url"`
		AccessToken string `json:"accessToken"`
	}
	invalid := errors.New("SCM 快捷绑定未就绪或授权参数不匹配")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !h.ready || dec.Decode(&a) != nil || a.URL == "" || a.AccessToken == "" {
		return invalid
	}
	for i, s := range h.cfg.Services {
		if s.ID != downstream.QuickSCMID {
			continue
		}
		if s.Kind != "http" || s.Profile != "scm" || s.URL != a.URL || s.CAPEM != "" {
			return invalid
		}
		current, err := h.e.Service(s.ID)
		if err != nil || !reflect.DeepEqual(current, s) {
			return invalid
		}
		if err := downstream.CheckQuickSCMSource(s); err != nil {
			return err
		}
		if err := h.e.UpdateServiceToken(downstream.QuickSCMID, a.URL, a.AccessToken); err != nil {
			return err
		}
		h.cfg.Services[i].Token = a.AccessToken
		return nil
	}
	return invalid
}

func (h *host) quick(parent context.Context, q cmd) (any, error) {
	home, err := os.UserHomeDir()
	var a quickArgs
	if err != nil || json.Unmarshal(q.Args, &a) != nil {
		return nil, errors.New("无法读取本机来源")
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	switch q.Op {
	case "memory_roles", "memory_preset":
		roles, e := rolememory.List(ctx, home)
		if e != nil || len(roles) == 0 {
			return nil, errors.New("未找到可安全读取的本机岗位。请检查 Codex 中的岗位记忆服务、配置和岗位登记。")
		}
		if q.Op == "memory_roles" {
			return roles, nil
		}
		for _, role := range roles {
			if role.ID == a.Selection && role.Pin == a.Pin {
				return downstream.MemoryPreset(a.Project, role)
			}
		}
		return nil, errors.New("岗位来源已变化，请重新选择。")
	case "wechat_choices":
		return h.admin.WechatChoices(ctx, home, a.Query)
	case "wechat_preset":
		if a.Project == "" || a.Selection == "" {
			return nil, errors.New("请先选择项目和会话")
		}
		s, e := h.admin.WechatPreset(ctx, home, downstream.ScopedID("wechat", a.Project, a.Selection), a.Selection)
		if e != nil {
			return nil, e
		}
		if s.SourceDigest != a.Pin {
			return nil, errors.New("微信来源或账号已变化，请重新查找会话。")
		}
		return s, nil
	case "scm_preset", "scm_rules":
		s, e := downstream.SCMPreset(home)
		if e != nil {
			return nil, e
		}
		if q.Op == "scm_preset" {
			return s, nil
		}
		if a.URL != s.URL || a.AccessToken == "" {
			return nil, errors.New("SCM 地址或授权已变化，请重新绑定。")
		}
		s.Token = a.AccessToken
		return h.admin.SCMRules(ctx, s)
	}
	return nil, errors.New("未知快捷绑定")
}

// Quick setup can authorize a new SCM before the project draft is applied.
// Never use an endpoint or CA supplied by the project. Compare the URL the
// owner reviewed with the current trusted registration on every operation.
func quickEndpoint(raw json.RawMessage) (downstream.Service, error) {
	home, err := os.UserHomeDir()
	var a quickArgs
	if err == nil && json.Unmarshal(raw, &a) == nil {
		if s, e := downstream.SCMPreset(home); e == nil && s.URL == a.URL {
			return s, nil
		}
	}
	return downstream.Service{}, errors.New("SCM 来源已变化，请重新核对。")
}

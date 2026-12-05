package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 交互授权（扫码、设备码、验证码，spec §6）的会话管理。
//
// 进行中的 vfs.AuthSession 只在内存里（驱动对象无法持久化，守护进程重启后需要重新扫码）。
// 添加前扫码（storageID=0）完成后，授权结果加密写进 auth_sessions_pending，Add 时凭会话 ID 取用一次。
const (
	loginTTL       = 15 * time.Minute
	loginResultTTL = 30 * time.Minute
	maxLogins      = 256
)

type loginSession struct {
	mu        sync.Mutex
	id        string
	userID    int64
	tokenID   int64
	storageID int64
	driver    string
	info      vfs.DriverInfo
	sess      vfs.AuthSession
	expires   time.Time
	// writeBack 是对已保存存储登录时随 /login/start 提交的配置补丁（含要清掉的旧密钥，值为 nil / ""），
	// 登录成功后与授权结果一起写回；为空表示没有补丁。
	writeBack map[string]any
}

type loginManager struct {
	e  *Engine
	mu sync.Mutex
	m  map[string]*loginSession
}

func newLoginManager(e *Engine) *loginManager {
	return &loginManager{e: e, m: map[string]*loginSession{}}
}

func randomID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (lm *loginManager) sweep() {
	now := time.Now()
	lm.mu.Lock()
	var dead []*loginSession
	for id, s := range lm.m {
		if now.After(s.expires) {
			dead = append(dead, s)
			delete(lm.m, id)
		}
	}
	lm.mu.Unlock()
	for _, s := range dead {
		s.sess.Close()
	}
}

func (lm *loginManager) closeAll() {
	lm.mu.Lock()
	all := lm.m
	lm.m = map[string]*loginSession{}
	lm.mu.Unlock()
	for _, s := range all {
		s.sess.Close()
	}
}

func (lm *loginManager) remove(id string) {
	lm.mu.Lock()
	s := lm.m[id]
	delete(lm.m, id)
	lm.mu.Unlock()
	if s != nil {
		s.sess.Close()
	}
}

// sameActor 判断会话属于同一个身份（同一账号；以令牌发起的会话只能由同一令牌继续）。
func sameActor(p *Principal, userID, tokenID int64) bool {
	return p != nil && p.UserID == userID && p.TokenID == tokenID
}

func (lm *loginManager) start(ctx context.Context, s *storagesAPI, p *Principal, id int64, driver string, cfg map[string]any) (string, vfs.AuthStep, error) {
	e := lm.e
	a, err := e.access(ctx, p)
	if err != nil {
		return "", vfs.AuthStep{}, err
	}
	var full vfs.Config
	var info vfs.DriverInfo
	var drv vfs.Driver
	var owner int64
	var writeBack map[string]any
	name := ""
	if id > 0 {
		rec, in, err := s.manageable(ctx, a, id)
		if err != nil {
			return "", vfs.AuthStep{}, err
		}
		fresh, err := e.st.StorageByID(ctx, rec.ID)
		if err != nil {
			return "", vfs.AuthStep{}, err
		}
		drv, info, owner, name = in.drv, in.info, fresh.OwnerID, fresh.Name
		full = vfs.Config{}
		for k, v := range fresh.Config {
			full[k] = v
		}
		for k, v := range fresh.Secrets {
			full[k] = v
		}
		if len(cfg) > 0 {
			// 已保存的存储带补丁登录：规则与 Update 一致——改了 Endpoint 字段必须重新输入全部（非登录填写的）密钥，
			// 旧密钥一律不带去新地址；登录成功后把补丁写回。
			full, writeBack, err = loginPatch(info, fresh.Config, fresh.Secrets, cfg)
			if err != nil {
				return "", vfs.AuthStep{}, err
			}
			cfg = nil
		}
	} else {
		var ok bool
		drv, ok = vfs.Lookup(driver)
		if !ok {
			return "", vfs.AuthStep{}, vfs.Errorf("login", "", vfs.ErrInvalidConfig, "没有这种存储驱动：%s", driver)
		}
		info = drv.Info()
		if err := s.canAdd(ctx, a, info); err != nil {
			return "", vfs.AuthStep{}, err
		}
		owner = ownerFor(p)
		full = vfs.Config{}
	}
	if len(cfg) > 0 {
		pt, err := parsePatch(info, cfg)
		if err != nil {
			return "", vfs.AuthStep{}, err
		}
		for k, v := range pt.set {
			if v == nil {
				delete(full, k)
			} else {
				full[k] = v
			}
		}
		for k, v := range pt.secrets {
			if v == "" {
				delete(full, k)
			} else {
				full[k] = v
			}
		}
	}
	au, ok := drv.(vfs.Authenticator)
	if !ok || info.Auth == nil {
		return "", vfs.AuthStep{}, vfs.Errorf("login", "", vfs.ErrNotSupported, "这种存储不需要扫码或验证码登录")
	}
	if m := authMode(info, full); info.Auth.IsWebViewMode(m) && !vfs.HasClientCap(ctx, vfs.ClientCapWebView) {
		// 内嵌官方登录页只有图形客户端能显示；Web 界面、命令行、MCP 发起时直接拒绝，提示改用别的方式。
		return "", vfs.AuthStep{}, vfs.Errorf("login", "", vfs.ErrNotSupported,
			"这种登录方式需要在 LemuniDrive 客户端（电脑或手机）里打开官方登录页完成，请在客户端里登录，或改用扫码 / 粘贴 Cookie 或令牌")
	}
	lm.mu.Lock()
	n := len(lm.m)
	lm.mu.Unlock()
	if n >= maxLogins {
		lm.sweep()
		return "", vfs.AuthStep{}, vfs.Errorf("login", "", vfs.ErrRateLimited, "进行中的登录过多，请稍后再试")
	}
	deps := e.depsFor(&store.Storage{Name: name, Driver: info.ID, OwnerID: owner}, info)
	sess, err := au.StartAuth(ctx, full, deps)
	if err != nil {
		return "", vfs.AuthStep{}, err
	}
	ls := &loginSession{id: randomID(), userID: p.UserID, tokenID: p.TokenID, storageID: id, driver: info.ID, info: info, sess: sess,
		expires: time.Now().Add(loginTTL), writeBack: writeBack}
	step := sess.Current()
	if !step.ExpiresAt.IsZero() && step.ExpiresAt.Add(5*time.Minute).After(ls.expires) {
		ls.expires = step.ExpiresAt.Add(5 * time.Minute)
	}
	lm.mu.Lock()
	lm.m[ls.id] = ls
	lm.mu.Unlock()
	return ls.id, step, nil
}

func (lm *loginManager) poll(ctx context.Context, p *Principal, sid string, inputs map[string]string) (vfs.AuthStep, error) {
	e := lm.e
	lm.mu.Lock()
	ls := lm.m[sid]
	lm.mu.Unlock()
	if ls == nil || !sameActor(p, ls.userID, ls.tokenID) || time.Now().After(ls.expires) {
		return vfs.AuthStep{}, vfs.Errorf("login", "", vfs.ErrNotExist, "登录会话不存在或已过期，请重新开始")
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	step, err := ls.sess.Poll(ctx, inputs)
	if err != nil {
		return vfs.AuthStep{}, err
	}
	switch step.Kind {
	case "done":
		result := ls.sess.Result()
		lm.remove(sid)
		if k := ls.info.AccountField; k != "" && step.Account == "" {
			step.Account = (vfs.Config{"v": result[k]}).String("v")
		}
		if ls.storageID > 0 {
			err := lm.applyResult(ctx, p, ls, result)
			if err != nil {
				return vfs.AuthStep{}, err
			}
			return step, nil
		}
		// 添加前扫码：结果加密暂存，Add 凭会话 ID 取用
		data, err := json.Marshal(filterResult(ls.info, result))
		if err != nil {
			return vfs.AuthStep{}, err
		}
		stepJSON, _ := json.Marshal(vfs.AuthStep{Kind: "done", Status: step.Status, Message: step.Message, Account: step.Account})
		if err := e.st.SavePendingAuth(ctx, &store.PendingAuth{
			ID: sid, UserID: ls.userID, TokenID: ls.tokenID, Driver: ls.driver, Data: string(data), Step: stepJSON,
			Expires: e.st.Now().Add(loginResultTTL),
		}); err != nil {
			return vfs.AuthStep{}, err
		}
		return step, nil
	case "failed", "expired":
		lm.remove(sid)
	}
	return step, nil
}

// authMode 取当前配置选择的登录方式（未填时取字段默认值；只有一种方式时就是它）。
func authMode(info vfs.DriverInfo, cfg vfs.Config) string {
	if info.Auth == nil {
		return ""
	}
	if info.Auth.ModeField == "" {
		if len(info.Auth.Modes) == 1 {
			return info.Auth.Modes[0]
		}
		return ""
	}
	if m := cfg.String(info.Auth.ModeField); m != "" {
		return m
	}
	for _, f := range info.Fields {
		if f.Key == info.Auth.ModeField && f.Default != nil {
			return (vfs.Config{"v": f.Default}).String("v")
		}
	}
	return ""
}

// filterResult 只保留驱动声明过的字段。
func filterResult(info vfs.DriverInfo, result map[string]any) map[string]any {
	fm := fieldMap(info)
	out := map[string]any{}
	for k, v := range result {
		if _, ok := fm[k]; ok {
			out[k] = v
		}
	}
	return out
}

func decodeResult(data string) (map[string]any, error) {
	out := map[string]any{}
	if data == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		return nil, vfs.Errorf("login", "", vfs.ErrInvalidConfig, "授权结果损坏，请重新扫码")
	}
	return out, nil
}

// applyResult 把授权结果写回已保存的存储并恢复状态。
func (lm *loginManager) applyResult(ctx context.Context, p *Principal, ls *loginSession, result map[string]any) error {
	e := lm.e
	secretKeys := map[string]bool{}
	for _, k := range ls.info.SecretKeys() {
		secretKeys[k] = true
	}
	changed := map[string]any{}
	for k, v := range ls.writeBack {
		changed[k] = v
	}
	for k, v := range filterResult(ls.info, result) {
		changed[k] = v
	}
	err := e.st.MergeStorageConfig(ctx, ls.storageID, changed, secretKeys)
	if err == nil {
		err = e.st.SetStorageStatus(ctx, ls.storageID, "ok", "")
	}
	name := ""
	if rec, rerr := e.st.StorageByID(ctx, ls.storageID); rerr == nil {
		name = rec.Name
	}
	e.dropInstance(ls.storageID)
	e.audit(ctx, p, auditRec{action: audit.ActStorageLogin, path: "/" + name, detail: map[string]any{"storage_id": ls.storageID}}, err)
	if err == nil {
		e.bus.Publish(Event{Type: "storage.status", UserID: p.UserID, Data: map[string]any{"id": ls.storageID, "name": name, "status": "ok"}})
	}
	return err
}

// completed 取出添加前扫码已完成的授权结果（同一身份、同一驱动）。
func (lm *loginManager) completed(ctx context.Context, p *Principal, sid, driver string) (*store.PendingAuth, error) {
	pa, err := lm.e.st.PendingAuthByID(ctx, sid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, vfs.Errorf("login", "", vfs.ErrNotExist, "登录会话不存在或已过期，请重新扫码")
		}
		return nil, err
	}
	if !sameActor(p, pa.UserID, pa.TokenID) || pa.Driver != driver || pa.StorageID != 0 {
		return nil, vfs.Errorf("login", "", vfs.ErrNotExist, "登录会话不存在或已过期，请重新扫码")
	}
	var step vfs.AuthStep
	if err := json.Unmarshal(pa.Step, &step); err != nil || step.Kind != "done" {
		return nil, vfs.Errorf("login", "", vfs.ErrConflict, "登录尚未完成")
	}
	return pa, nil
}

// loginPatch 按「已保存配置 + 补丁」算出登录用的完整配置，以及登录成功后要写回的改动（非密钥字段值为 nil 表示删除，
// 密钥字段值为 "" 表示清除）。改了 Endpoint 字段时与 Update 同样要求重新输入全部非登录填写的密钥，
// 并且不把任何旧密钥（包括登录填写的 Cookie、令牌）带进新地址的登录，写回时清掉没有重新给出的旧密钥。
func loginPatch(info vfs.DriverInfo, oldCfg map[string]any, oldSec map[string]string, in map[string]any) (vfs.Config, map[string]any, error) {
	pt, err := parsePatch(info, in)
	if err != nil {
		return nil, nil, err
	}
	fm := fieldMap(info)
	newCfg := map[string]any{}
	for k, v := range oldCfg {
		newCfg[k] = v
	}
	writeBack := map[string]any{}
	endpointChanged := false
	for k, v := range pt.set {
		old := vfs.Config(oldCfg).String(k)
		if v == nil {
			delete(newCfg, k)
		} else {
			newCfg[k] = v
		}
		writeBack[k] = v
		if fm[k].Endpoint && vfs.Config(newCfg).String(k) != old {
			endpointChanged = true
		}
	}
	newSec := map[string]string{}
	if endpointChanged {
		var missing []string
		for _, f := range info.Fields {
			if !f.Secret {
				continue
			}
			if v := pt.secrets[f.Key]; v != "" {
				newSec[f.Key] = v
				continue
			}
			if oldSec[f.Key] != "" {
				if !f.FromAuth {
					missing = append(missing, f.Label)
				}
				writeBack[f.Key] = ""
			}
		}
		if len(missing) > 0 {
			return nil, nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "修改了连接地址，必须重新输入：%s", strings.Join(missing, "、"))
		}
	} else {
		for k, v := range oldSec {
			newSec[k] = v
		}
		for k, v := range pt.secrets {
			if v == "" {
				delete(newSec, k)
			} else {
				newSec[k] = v
			}
		}
	}
	for k, v := range pt.secrets {
		if _, done := writeBack[k]; !done || v != "" {
			writeBack[k] = v
		}
	}
	full := vfs.Config{}
	for k, v := range newCfg {
		full[k] = v
	}
	for k, v := range newSec {
		full[k] = v
	}
	return full, writeBack, nil
}

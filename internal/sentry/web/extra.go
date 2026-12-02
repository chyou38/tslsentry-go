package web

// extra.go 承接 Python 版 sentry-viewer.py 的“设置/认证/推送/APP/皮肤/字体/音频/作品库/
// 文件浏览/清理”等长尾接口。原则：能用真实文件与真实系统命令实现的就真做，硬件或权限
// 不具备时明确返回失败原因，不返回假成功。

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	sentryconfig "github.com/chyou38/tslsentry-go/internal/sentry/config"
	"github.com/chyou38/tslsentry-go/internal/sentry/gadget"
)

// ---------- 通用 ----------

func (s *Server) rtFile(name string) string { return filepath.Join(s.Cfg.RuntimeDir, name) }
func (s *Server) skinDir() string           { return filepath.Join(s.Cfg.CacheDir, ".skins") }
func (s *Server) audioQDir() string         { return filepath.Join(s.Cfg.CacheDir, "boombox-queue") }
func (s *Server) audioDoneDir() string      { return filepath.Join(s.Cfg.CacheDir, "boombox-done") }
func (s *Server) fontDir() string           { return filepath.Join(s.Cfg.RuntimeDir, "fonts") }

func readJSONBody(r *http.Request, dst any, max int64) error {
	if max <= 0 {
		max = 1 << 20
	}
	return json.NewDecoder(io.LimitReader(r.Body, max)).Decode(dst)
}

func hasExt(name string, exts ...string) bool {
	e := strings.ToLower(filepath.Ext(name))
	for _, x := range exts {
		if e == strings.ToLower(x) {
			return true
		}
	}
	return false
}

func safeBase(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "/", "_")
	if name == "." || name == ".." || name == "" {
		return ""
	}
	return name
}

func tokenURL(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "=")
}

func (s *Server) readMultipart(r *http.Request, maxMem int64) (string, []byte, map[string]string, error) {
	if maxMem <= 0 {
		maxMem = 100 << 20
	}
	r.Body = http.MaxBytesReader(nil, r.Body, maxMem+1<<20)
	if err := r.ParseMultipartForm(maxMem); err != nil {
		return "", nil, nil, err
	}
	var fh *multipart.FileHeader
	if list := r.MultipartForm.File["file"]; len(list) > 0 {
		fh = list[0]
	}
	if fh == nil {
		for _, list := range r.MultipartForm.File {
			if len(list) > 0 {
				fh = list[0]
				break
			}
		}
	}
	if fh == nil {
		return "", nil, nil, fmt.Errorf("没有文件")
	}
	f, err := fh.Open()
	if err != nil {
		return "", nil, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxMem+1))
	if err != nil {
		return "", nil, nil, err
	}
	if int64(len(data)) > maxMem {
		return "", nil, nil, fmt.Errorf("文件超过 %dMB 上限", maxMem>>20)
	}
	fields := map[string]string{}
	for k, v := range r.MultipartForm.Value {
		if len(v) > 0 {
			fields[k] = v[0]
		}
	}
	return safeBase(fh.Filename), data, fields, nil
}

// mapArchive 把前端虚拟前缀 /archive 映射到缓存区真实目录，越界返回空。
func (s *Server) mapArchive(dir string) (real, virtual string) {
	dir = strings.TrimSpace(dir)
	dir = strings.ReplaceAll(dir, "\\", "/")
	if dir == "" {
		dir = "/archive"
	}
	if !strings.HasPrefix(dir, "/archive") {
		return "", ""
	}
	rel := strings.TrimPrefix(dir, "/archive")
	rel = strings.TrimPrefix(rel, "/")
	root := filepath.Clean(s.Cfg.DataDir)
	p := filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
	if p != root && !strings.HasPrefix(p, root+string(os.PathSeparator)) {
		return "", ""
	}
	return p, "/archive" + strings.TrimPrefix(filepath.ToSlash(rel), "/")
}

// ---------- 设置补充：高德 Key / 打开偏好 ----------

func (s *Server) amapKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	_, err := s.Settings.Save(func(st *sentryconfig.Settings) { st.AmapKey = strings.TrimSpace(body.Key) })
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) openPrefs(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) {
		if v, ok := body["view"].(string); ok {
			st.OpenView = v
		}
		if v, ok := body["autoplay"].(bool); ok {
			st.OpenAutoplay = v
		}
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------- 认证 ----------

func shaPw(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *Server) writeAuthConf(pass, user string) error {
	newsec := shaPw(tokenURL(32))
	newPass, newSha := pass, ""
	if newPass == "" && user != "" {
		newPass, newSha = s.auth.pass, s.auth.sha256
	}
	newUser := user
	if newUser == "" {
		newUser = s.auth.user
	}
	var lines []string
	if data, err := os.ReadFile(s.Cfg.AuthFile); err == nil {
		for _, ln := range strings.Split(string(data), "\n") {
			trim := strings.TrimSpace(ln)
			k := ""
			if i := strings.Index(trim, "="); i > 0 && !strings.HasPrefix(trim, "#") {
				k = strings.ToLower(strings.TrimSpace(trim[:i]))
			}
			switch k {
			case "pass", "sha256", "user":
				continue
			case "secret":
				continue
			}
			if trim != "" {
				lines = append(lines, ln)
			}
		}
	}
	if newUser != "" {
		lines = append(lines, "user="+newUser)
	}
	if newPass != "" {
		lines = append(lines, "pass="+newPass)
	}
	if newSha != "" {
		lines = append(lines, "sha256="+newSha)
	}
	lines = append(lines, "secret="+newsec)
	if err := os.MkdirAll(filepath.Dir(s.Cfg.AuthFile), 0o755); err != nil {
		return err
	}
	tmp := s.Cfg.AuthFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Cfg.AuthFile); err != nil {
		return err
	}
	s.auth.pass, s.auth.sha256, s.auth.secret = newPass, newSha, newsec
	s.auth.on = newPass != "" || newSha != ""
	s.auth.user = newUser
	return nil
}

var userRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]{2,24}$`)

func (s *Server) authUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		User string `json:"user"`
		Pass string `json:"pass"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if os.Getenv("TSF_AUTH_USER") != "" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "用户名由环境变量 TSF_AUTH_USER 控制, 改文件不生效"})
		return
	}
	if s.auth.on && !s.auth.pwOK(body.Pass) {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "密码不对"})
		return
	}
	n := strings.TrimSpace(body.User)
	if !userRe.MatchString(n) {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "用户名 2-24 位, 仅字母/数字/下划线/点/横线"})
		return
	}
	if n == s.auth.user {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "和当前用户名一样"})
		return
	}
	if err := s.writeAuthConf("", n); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "写入失败: " + err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "tsf_sess", Value: s.auth.token(time.Now().Add(30 * 24 * time.Hour).Unix()),
		Path: "/", MaxAge: 30 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "用户名已更新, 其它设备需要重新登录", "user": s.auth.user})
}

func (s *Server) authPass(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if os.Getenv("TSF_AUTH_PASS") != "" || os.Getenv("TSF_AUTH_SHA256") != "" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "密码由环境变量控制, 改文件不生效"})
		return
	}
	if s.auth.on && !s.auth.pwOK(body.Old) {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "原密码不对"})
		return
	}
	n := strings.TrimSpace(body.New)
	if len(n) < 6 {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "新密码至少 6 位"})
		return
	}
	if s.auth.on && n == s.auth.pass {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "新密码不能和原密码一样"})
		return
	}
	if err := s.writeAuthConf(n, ""); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "写入失败: " + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "密码已更新, 其它设备需要重新登录", "user": s.auth.user})
}

// ---------- 飞书/APP 推送配置 ----------

var notifyMu sync.Mutex

type notifyConf map[string]any

func (s *Server) notifyPath() string {
	if v := os.Getenv("TSF_NOTIFY_CONF"); v != "" {
		return v
	}
	return s.rtFile("notify.json")
}

func (s *Server) notifyLoad() notifyConf {
	c := notifyConf{
		"enabled": false, "mode": "dm", "webhook": "", "app_id": "", "app_secret": "",
		"receive_id": "", "public_url": "", "saved": false, "delay": 20,
		"media": "thumb", "quality": "480p", "vdur": 30,
		"watch_svc": false, "watch_mem": true, "watch_mpp": true, "watch_lun": true, "watch_oom": true,
		"app_enabled": false, "app_token": "", "app_ws_open": false, "login_notify": true,
	}
	if data, err := os.ReadFile(s.notifyPath()); err == nil {
		var raw map[string]any
		if json.Unmarshal(data, &raw) == nil {
			for k, v := range raw {
				c[k] = v
			}
		}
	}
	return c
}

func (s *Server) notifySave(patch map[string]any) (notifyConf, error) {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	c := s.notifyLoad()
	for k, v := range patch {
		if _, ok := c[k]; ok {
			c[k] = v
		}
	}
	if b, _ := c["app_enabled"].(bool); b && strings.TrimSpace(fmt.Sprint(c["app_token"])) == "" {
		c["app_token"] = tokenURL(24)
	}
	data, _ := json.MarshalIndent(c, "", " ")
	if err := os.MkdirAll(filepath.Dir(s.notifyPath()), 0o755); err != nil {
		return c, err
	}
	tmp := s.notifyPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return c, err
	}
	return c, os.Rename(tmp, s.notifyPath())
}

func (s *Server) notifyStatePath() string {
	if v := os.Getenv("TSF_NOTIFY_STATE"); v != "" {
		return v
	}
	return s.rtFile("notify-state.json")
}

func (s *Server) appQueuePath() string {
	if v := os.Getenv("TSF_APP_QUEUE"); v != "" {
		return v
	}
	return s.rtFile("app-notifications.json")
}

func boolVal(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "1" || strings.EqualFold(x, "true")
	case float64:
		return x != 0
	}
	return false
}

func strVal(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
func intVal(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

func (s *Server) notifyStatus() map[string]any {
	c := s.notifyLoad()
	hasSecret := strVal(c["app_secret"]) != ""
	dmReady := strVal(c["app_id"]) != "" && hasSecret && strVal(c["receive_id"]) != ""
	last := map[string]any{}
	if data, err := os.ReadFile(s.notifyStatePath()); err == nil {
		_ = json.Unmarshal(data, &last)
	}
	out := map[string]any{}
	for k, v := range c {
		out[k] = v
	}
	delete(out, "app_secret")
	out["has_secret"] = hasSecret
	out["dm_ready"] = dmReady
	out["last"] = last
	out["app_pending"] = s.appQueueLen()
	out["app_ws_active"] = s.wsActive()
	out["app_last"] = map[string]any{}
	return out
}

func (s *Server) notifyAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.notifyStatus())
}

func (s *Server) notifySaveAPI(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if err := readJSONBody(r, &patch, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	c, err := s.notifySave(patch)
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "app_token": c["app_token"]})
}

func (s *Server) notifyHTTP(method, path string, body []byte, ctype string) ([]byte, error) {
	req, err := http.NewRequest(method, path, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ctype)
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return out, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func (s *Server) feishuToken(c notifyConf) (string, error) {
	body, _ := json.Marshal(map[string]string{"app_id": strVal(c["app_id"]), "app_secret": strVal(c["app_secret"])})
	out, err := s.notifyHTTP("POST", "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal", body, "application/json")
	if err != nil {
		return "", err
	}
	var j struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Tok  string `json:"tenant_access_token"`
	}
	if err := json.Unmarshal(out, &j); err != nil {
		return "", err
	}
	if j.Code != 0 || j.Tok == "" {
		return "", fmt.Errorf("飞书鉴权失败: %s", j.Msg)
	}
	return j.Tok, nil
}

func (s *Server) feishuSendText(text string) error {
	c := s.notifyLoad()
	if strVal(c["mode"]) == "group" && strVal(c["webhook"]) != "" {
		body, _ := json.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": text}})
		_, err := s.notifyHTTP("POST", strVal(c["webhook"]), body, "application/json")
		return err
	}
	tok, err := s.feishuToken(c)
	if err != nil {
		return err
	}
	recv := strVal(c["receive_id"])
	if recv == "" {
		return fmt.Errorf("未配置接收人")
	}
	rtype := strVal(c["receive_id_type"])
	if rtype == "" {
		if strings.HasPrefix(recv, "oc_") {
			rtype = "chat_id"
		} else {
			rtype = "open_id"
		}
	}
	body, _ := json.Marshal(map[string]any{"receive_id": recv, "msg_type": "text",
		"content": `{"text":` + strconv.Quote(text) + `}`})
	u := "https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=" + url.QueryEscape(rtype)
	req, _ := http.NewRequest("POST", u, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var j struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	_ = json.Unmarshal(out, &j)
	if resp.StatusCode >= 300 || j.Code != 0 {
		return fmt.Errorf("飞书发送失败: %s %s", j.Msg, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Server) notifySaveLast(ok bool, msg string) {
	last := map[string]any{"ok": ok, "msg": msg, "at": time.Now().Unix()}
	data, _ := json.Marshal(last)
	_ = os.WriteFile(s.notifyStatePath(), data, 0o644)
}

func (s *Server) notifyTest(w http.ResponseWriter, r *http.Request) {
	var err error
	if evs := s.Scanner.Events(false)["SentryClips"]; len(evs) > 0 {
		err = s.feishuSendCard(s.eventCard("SentryClips", evs[0], true))
	} else {
		err = s.feishuSendText("TSL哨兵云 测试消息：" + time.Now().Format("2006-01-02 15:04:05"))
	}
	if err != nil {
		s.notifySaveLast(false, err.Error())
		writeJSON(w, 200, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	s.notifySaveLast(true, "测试消息已发送")
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "测试消息已发送"})
}

// ---------- APP 通知队列 ----------

type appQueueFile struct {
	Events []map[string]any `json:"events"`
	NextID int              `json:"next_id"`
}

func (s *Server) appQueueLoad() appQueueFile {
	var q appQueueFile
	if data, err := os.ReadFile(s.appQueuePath()); err == nil {
		_ = json.Unmarshal(data, &q)
	}
	return q
}

func (s *Server) appQueueSave(q appQueueFile) {
	_ = os.MkdirAll(filepath.Dir(s.appQueuePath()), 0o755)
	data, _ := json.Marshal(q)
	_ = os.WriteFile(s.appQueuePath(), data, 0o600)
}

func (s *Server) appQueueLen() int { return len(s.appQueueLoad().Events) }

func (s *Server) appEnqueue(item map[string]any) int {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	q := s.appQueueLoad()
	id := q.NextID
	for _, e := range q.Events {
		if v := intVal(e["id"]); v >= id {
			id = v + 1
		}
	}
	if id < 1 {
		id = 1
	}
	q.NextID = id + 1
	item["id"] = id
	item["ts"] = time.Now().Unix()
	q.Events = append(q.Events, item)
	if len(q.Events) > 200 {
		q.Events = q.Events[len(q.Events)-200:]
	}
	s.appQueueSave(q)
	s.wsBroadcast(item)
	_ = os.WriteFile(s.rtFile("app-notify-state.json"),
		[]byte(fmt.Sprintf(`{"last":%d}`, id)), 0o644)
	return id
}

func (s *Server) appTokenOK(r *http.Request) bool {
	c := s.notifyLoad()
	if !boolVal(c["app_enabled"]) {
		return false
	}
	want := strVal(c["app_token"])
	got := strings.TrimSpace(r.URL.Query().Get("token"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-TSF-App-Token"))
	}
	return want != "" && got == want
}

func (s *Server) appPoll(w http.ResponseWriter, r *http.Request) {
	if !s.appTokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "msg": "APP 通知令牌无效"})
		return
	}
	notifyMu.Lock()
	q := s.appQueueLoad()
	take := q.Events
	if len(take) > 5 {
		take = take[:5]
	}
	if r.URL.Query().Get("peek") != "1" && len(take) > 0 {
		q.Events = q.Events[len(take):]
		s.appQueueSave(q)
	}
	notifyMu.Unlock()
	items := make([]map[string]any, 0, len(take))
	for _, e := range take {
		items = append(items, map[string]any{
			"id": intVal(e["id"]), "title": strVal(e["title"]),
			"body": strVal(e["body"]), "url": strVal(e["url"]),
		})
	}
	writeJSON(w, 200, items)
}

func (s *Server) appNotifications(w http.ResponseWriter, r *http.Request) {
	if !s.appTokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "msg": "APP 通知令牌无效"})
		return
	}
	after := intVal(r.URL.Query().Get("after"))
	limit := intVal(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	notifyMu.Lock()
	q := s.appQueueLoad()
	notifyMu.Unlock()
	ev := []map[string]any{}
	for _, e := range q.Events {
		if intVal(e["id"]) > after && len(ev) < limit {
			ev = append(ev, e)
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "events": ev, "latest": q.NextID - 1, "pending": len(q.Events), "server_time": time.Now().Unix()})
}

func (s *Server) appAck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []int `json:"ids"`
	}
	_ = readJSONBody(r, &body, 1<<20)
	want := map[int]bool{}
	for _, id := range body.IDs {
		want[id] = true
	}
	notifyMu.Lock()
	q := s.appQueueLoad()
	before := len(q.Events)
	kept := q.Events[:0]
	for _, e := range q.Events {
		if id := intVal(e["id"]); !want[id] {
			kept = append(kept, e)
		}
	}
	q.Events = kept
	s.appQueueSave(q)
	notifyMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "removed": before - len(kept)})
}

func (s *Server) appTest(w http.ResponseWriter, r *http.Request) {
	c := s.notifyLoad()
	if !boolVal(c["app_enabled"]) {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "APP 通道未启用"})
		return
	}
	s.appEnqueue(map[string]any{"title": "测试通知", "body": "TSL哨兵云 APP 通道正常", "cat": "test"})
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "测试通知已写入待取队列"})
}

func (s *Server) appTokenRotate(w http.ResponseWriter, r *http.Request) {
	_, err := s.notifySave(map[string]any{"app_token": tokenURL(24)})
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已生成新令牌"})
}

// appOverview 供 WebToApp 首页一次拉齐同步/存储/服务项与事件计数。
func (s *Server) appOverview(w http.ResponseWriter, r *http.Request) {
	if !s.appTokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "msg": "APP 通知令牌无效"})
		return
	}
	events := s.Scanner.Events(false)
	counts := map[string]int{}
	for k, v := range events {
		counts[k] = len(v)
	}
	var latest map[string]any
	for _, ev := range events["SentryClips"] {
		cams := []string{}
		for _, v := range ev.Videos {
			if v.Cam != "" && !containsStr(cams, v.Cam) {
				cams = append(cams, v.Cam)
			}
		}
		first := ""
		if len(ev.Videos) > 0 {
			first = ev.Videos[0].F
		}
		latest = map[string]any{"cat": "SentryClips", "name": ev.Name, "videos": len(ev.Videos),
			"cams": cams, "size": ev.Size, "meta": ev.Meta, "first_video": first}
		break
	}
	conf := s.notifyLoad()
	st := s.Settings.Load()
	attached := gadget.ReadStatus("").LUNBacked
	cacheOK := false
	if f, err := os.Stat(s.Cfg.CacheDir); err == nil && f.IsDir() {
		cacheOK = true
	}
	items := []map[string]any{
		{"name": "哨兵监听", "ok": true, "detail": "服务在线"},
		{"name": "USB 设备", "ok": attached, "detail": map[bool]string{true: "已连接", false: "未连接"}[attached]},
		{"name": "缓存", "ok": cacheOK, "detail": s.Cfg.CacheDir},
		{"name": "通知", "ok": boolVal(conf["app_enabled"]) && strVal(conf["app_token"]) != "",
			"detail": map[bool]string{true: "APP 通道已开", false: "APP 通道未开"}[boolVal(conf["app_enabled"])]},
		{"name": "存储", "ok": attached, "detail": map[bool]string{true: "可读", false: "未就绪"}[attached]},
	}
	okN := 0
	for _, x := range items {
		if x["ok"] == true {
			okN++
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "version": Version, "server_time": time.Now().Unix(),
		"live": s.liveStatus(),
		"drive": map[string]any{"on": st.DriveLock, "pace": st.ArchivePace, "locked": s.carWriting(),
			"attached": attached, "car_writing": s.carWriting()},
		"counts": counts, "latest_sentry": latest,
		"services": map[string]any{"ok": okN, "total": len(items), "items": items},
	})
}

func containsStr(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// appPrepare 供 WebToApp 打开播放器前确认素材；Go 版直接提供原画，不做额外转码。
func (s *Server) appPrepare(w http.ResponseWriter, r *http.Request) {
	if !s.appTokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "msg": "APP 通知令牌无效"})
		return
	}
	u := r.URL.Query().Get("u")
	cat, name, fn, ok := parseMediaURL(u)
	if !ok {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "路径无效"})
		return
	}
	local, imgRel := s.resolve(cat, name, fn)
	if local == "" && imgRel == "" {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "文件不存在"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "full": true, "queued": false})
}

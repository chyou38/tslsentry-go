package web

// feishumedia.go：飞书视频/图片真推送。
//
// 之前 push 只发一条带链接的文字, 用户要的"视频推送"在飞书里看不到片子。
// 这里走开放平台 im/v1/files(mp4) / im/v1/images 上传后再发 media/image 消息;
// 超过飞书上限或上传失败时退回文字链接, 不让整条推送失败。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const feishuMediaMax = 28 << 20 // 飞书文件上限 30MB, 留余量

func (s *Server) feishuRecv(c notifyConf) (string, string, error) {
	recv := strVal(c["receive_id"])
	if recv == "" {
		return "", "", fmt.Errorf("未配置接收人")
	}
	rtype := strVal(c["receive_id_type"])
	if rtype == "" {
		if strings.HasPrefix(recv, "oc_") {
			rtype = "chat_id"
		} else {
			rtype = "open_id"
		}
	}
	return recv, rtype, nil
}

func (s *Server) feishuSendMsg(msgType string, content any) error {
	c := s.notifyLoad()
	tok, err := s.feishuToken(c)
	if err != nil {
		return err
	}
	recv, rtype, err := s.feishuRecv(c)
	if err != nil {
		return err
	}
	// 飞书要求 content 是 JSON 字符串 (卡片传 map 时先序列化)
	cs, ok := content.(string)
	if !ok {
		b, _ := json.Marshal(content)
		cs = string(b)
	}
	body, _ := json.Marshal(map[string]any{"receive_id": recv, "msg_type": msgType, "content": cs})
	u := "https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=" + url.QueryEscape(rtype)
	req, _ := http.NewRequest("POST", u, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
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

func (s *Server) feishuUpload(path, kind string, dur int) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.Size() > feishuMediaMax {
		return "", fmt.Errorf("文件 %dMB 超过飞书上限", st.Size()>>20)
	}
	c := s.notifyLoad()
	tok, err := s.feishuToken(c)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if kind == "image" {
		_ = w.WriteField("image_type", "message")
	} else {
		_ = w.WriteField("file_type", "mp4")
		_ = w.WriteField("file_name", filepath.Base(path))
		_ = w.WriteField("duration", strconv.Itoa(dur*1000)) // 飞书 duration 单位毫秒
	}
	field := "file"
	if kind == "image" {
		field = "image" // 飞书 im/v1/images 的表单字段名是 image, 用 file 会 234001
	}
	fw, err := w.CreateFormFile(field, filepath.Base(path))
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(fw, f); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	u := "https://open.feishu.cn/open-apis/im/v1/files"
	if kind == "image" {
		u = "https://open.feishu.cn/open-apis/im/v1/images"
	}
	req, _ := http.NewRequest("POST", u, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := (&http.Client{Timeout: 180 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var j struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			FileKey  string `json:"file_key"`
			ImageKey string `json:"image_key"`
		} `json:"data"`
	}
	_ = json.Unmarshal(out, &j)
	if resp.StatusCode >= 300 || j.Code != 0 {
		return "", fmt.Errorf("飞书上传失败: %s %s", j.Msg, strings.TrimSpace(string(out)))
	}
	if kind == "image" {
		return j.Data.ImageKey, nil
	}
	return j.Data.FileKey, nil
}

// feishuSendVideo 上传 mp4 并以视频消息发出; 太大/失败返回错误由调用方退链接。
func (s *Server) feishuSendVideo(path string, dur int, imageKey string) error {
	key, err := s.feishuUpload(path, "mp4", dur)
	if err != nil {
		return err
	}
	content := `{"file_key":` + strconv.Quote(key)
	if imageKey != "" {
		content += `,"image_key":` + strconv.Quote(imageKey) // 视频消息封面缩略图
	}
	content += `}`
	return s.feishuSendMsg("media", content)
}

func (s *Server) feishuSendImage(path string) error {
	key, err := s.feishuUpload(path, "image", 0)
	if err != nil {
		return err
	}
	return s.feishuSendMsg("image", `{"image_key":`+strconv.Quote(key)+`}`)
}

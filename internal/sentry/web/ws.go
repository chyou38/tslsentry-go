package web

// ws.go：给 WebToApp/PWA 的 /api/app/ws 提供最小 WebSocket 推送。
// 只支持文本帧与 ping/pong，不实现分片；通知量小，够用且不引入额外依赖。

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type wsClient struct {
	conn net.Conn
	mu   sync.Mutex
}

func (c *wsClient) sendJSON(v any) error {
	data, _ := json.Marshal(v)
	return c.sendFrame(0x1, data)
}

func (c *wsClient) sendFrame(opcode byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	first := byte(0x80 | (opcode & 0x0F))
	n := len(payload)
	var head []byte
	if n < 126 {
		head = []byte{first, byte(n)}
	} else if n < 65536 {
		head = []byte{first, 126, 0, 0}
		binary.BigEndian.PutUint16(head[2:], uint16(n))
	} else {
		head = []byte{first, 127, 0, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint64(head[2:], uint64(n))
	}
	if _, err := c.conn.Write(head); err != nil {
		return err
	}
	_, err := c.conn.Write(payload)
	return err
}

func (s *Server) wsBroadcast(item map[string]any) {
	s.wsMu.Lock()
	clients := make([]*wsClient, 0, len(s.wsClients))
	for c := range s.wsClients {
		clients = append(clients, c)
	}
	s.wsMu.Unlock()
	for _, c := range clients {
		if err := c.sendJSON(item); err != nil {
			_ = c.conn.Close()
			s.wsMu.Lock()
			delete(s.wsClients, c)
			s.wsMu.Unlock()
		}
	}
}

func (s *Server) wsActive() int {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	return len(s.wsClients)
}

func (s *Server) appWS(w http.ResponseWriter, r *http.Request) {
	if !s.appTokenOK(r) {
		writeJSON(w, 403, map[string]any{"ok": false, "msg": "APP 令牌无效"})
		return
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" || r.Header.Get("Upgrade") == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "需要 WebSocket 升级请求"})
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "连接不支持升级"})
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return
	}
	accept := key + wsGUID
	sum := sha1.Sum([]byte(accept))
	accept = base64.StdEncoding.EncodeToString(sum[:])
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
	client := &wsClient{conn: conn}
	s.wsMu.Lock()
	if s.wsClients == nil {
		s.wsClients = map[*wsClient]bool{}
	}
	if len(s.wsClients) >= 8 {
		s.wsMu.Unlock()
		_ = conn.Close()
		return
	}
	s.wsClients[client] = true
	s.wsMu.Unlock()
	defer func() {
		s.wsMu.Lock()
		delete(s.wsClients, client)
		s.wsMu.Unlock()
		_ = conn.Close()
	}()
	// 欢迎帧让客户端立即确认通道可用。
	_ = client.sendJSON(map[string]any{"type": "hello", "msg": "TSL哨兵云 APP 通道已连接"})
	reader := bufio.NewReader(conn)
	for {
		op, payload, err := readWSFrame(reader)
		if err != nil {
			return
		}
		switch op {
		case 0x8: // close
			_ = client.sendFrame(0x8, nil)
			return
		case 0x9: // ping
			_ = client.sendFrame(0xA, payload)
		case 0x1:
			// 客户端消息只用于保活，不处理业务。
		}
	}
}

func readWSFrame(r *bufio.Reader) (byte, []byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(r, head); err != nil {
		return 0, nil, err
	}
	op := head[0] & 0x0F
	masked := head[1]&0x80 != 0
	n := int(head[1] & 0x7F)
	if n == 126 {
		b := make([]byte, 2)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint16(b))
	} else if n == 127 {
		b := make([]byte, 8)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint64(b))
	}
	if n > 2<<20 {
		return 0, nil, fmt.Errorf("frame too large")
	}
	var mask []byte
	if masked {
		mask = make([]byte, 4)
		if _, err := io.ReadFull(r, mask); err != nil {
			return 0, nil, err
		}
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range p {
			p[i] ^= mask[i&3]
		}
	}
	return op, p, nil
}

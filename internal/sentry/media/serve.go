// Package media 负责原片直出、缩略图与六路合成。
package media

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// ServeLocal 用 http.ServeContent 直出本地文件，自带 Range / 206 / HEAD。
func ServeLocal(w http.ResponseWriter, r *http.Request, path, contentType string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("不是普通文件")
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, filepath.Base(path), st.ModTime(), f)
	return nil
}

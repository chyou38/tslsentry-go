// 临时诊断工具：列出镜像内 TeslaCam 目录，排查 RecentClips 是否被索引。
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/imgsrc"
)

func main() {
	p := "/mnt/tsf-storage/images/teslacam.img"
	if len(os.Args) > 1 {
		p = os.Args[1]
	}
	s, err := imgsrc.Open(p, 20*time.Second)
	if err != nil {
		fmt.Println("open err:", err)
		return
	}
	fmt.Println("ROOT:", s.List(""))
	for _, d := range []string{"RecentClips", "SavedClips", "SentryClips"} {
		names := s.List(d)
		fmt.Printf("%s: count=%d\n", d, len(names))
		for i, n := range names {
			if i >= 12 {
				break
			}
			fmt.Println("   ", n)
		}
	}
}

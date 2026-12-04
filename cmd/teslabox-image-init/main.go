package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/chyou38/tslsentry-go/internal/imageinit"
	"github.com/chyou38/tslsentry-go/internal/system"
)

const operationTimeout = 10 * time.Minute

func main() {
	options := imageinit.Options{}
	flag.StringVar(&options.DataRoot, "data-root", "/var/lib/teslabox", "已挂载的 XFS backing store")
	flag.StringVar(&options.ImagePath, "image", "/var/lib/teslabox/images/teslacam.img", "SentryPod 式裸 exFAT 虚拟盘镜像")
	flag.Int64Var(&options.SizeBytes, "size-bytes", 96_000_000_000, "车机看到并预分配的裸 exFAT 卷容量")
	flag.Int64Var(&options.WritableBytes, "writable-bytes", 0, "兼容旧参数；裸 exFAT 卷必须等于 size-bytes，0 表示不单独指定")
	flag.StringVar(&options.Label, "label", "TESLACAM", "Tesla 可识别的 exFAT 卷标")
	flag.BoolVar(&options.Execute, "execute", false, "实际创建并格式化镜像；默认仅预演")
	flag.BoolVar(&options.Execute, "execute", false, "实际创建并格式化镜像；默认仅预演")
	flag.Parse()
	if err := imageinit.RequireRoot(options.Execute); err != nil {
		fmt.Fprintf(os.Stderr, "镜像初始化失败: %v\n", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), operationTimeout)
	defer cancel()
	runner := system.NewOSRunner()
	result, err := imageinit.New(imageinit.NewOSInspector(runner), runner).Run(ctx, options)
	if err != nil {
		fmt.Fprintf(os.Stderr, "镜像初始化失败: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("backing store: %s (%s, reflink=%t)\n", result.Environment.DataRoot, result.Environment.FileSystem, result.Environment.Reflink)
	fmt.Printf("镜像: %s\n", result.Environment.ImagePath)
	writableBytes := options.WritableBytes
	if writableBytes == 0 {
		writableBytes = options.SizeBytes
	}
	fmt.Printf("外层容量/车机可见容量/可写布局容量/安全余量: %d / %d / %d / %d bytes\n", result.Environment.TotalBytes, options.SizeBytes, writableBytes, result.Environment.TotalBytes-writableBytes)
	fmt.Printf("TeslaCam 裸 exFAT 卷容量: %d bytes（无 MBR/分区表，Music=0）\n", result.Layout.TeslaCamBytes)
	for index, command := range result.Commands {
		fmt.Printf("%02d. %s %s\n", index+1, command.Name, strings.Join(command.Args, " "))
	}
	if result.WasExecuted {
		fmt.Println("TeslaCam 镜像初始化完成")
		return
	}
	fmt.Println("当前为 dry-run，未创建镜像；确认无误后增加 --execute")
}

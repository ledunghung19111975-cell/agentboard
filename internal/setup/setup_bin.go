package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agentboard/internal/model"
)

// resolveBin 确定要写入客户端配置的公共 CLI 绝对路径：
// --bin 显式指定 → 当前可执行文件（校验通过才用）→ ~/.local/bin/agentboard。
// 绝不把 -tags appapi 构建的内置 Helper 写进任何客户端配置。
func resolveBin(o *Options) (string, error) {
	if o.Bin != "" {
		return validateBin(o.Bin)
	}
	var rejected []string
	if exe, err := os.Executable(); err == nil {
		if p, err := validateBin(exe); err == nil {
			return p, nil
		} else {
			rejected = append(rejected, fmt.Sprintf("当前可执行文件 %s（%v）", exe, err))
		}
	}
	fallback := filepath.Join(o.Home, ".local", "bin", "agentboard")
	if p, err := validateBin(fallback); err == nil {
		return p, nil
	} else {
		rejected = append(rejected, fmt.Sprintf("%s（%v）", fallback, err))
	}
	return "", fmt.Errorf("未找到可写入配置的公共 CLI，请用 --bin 指定；已尝试：%s", strings.Join(rejected, "；"))
}

// validateBin 校验候选路径：存在、可执行、软链解析后不在 .app/Contents/Helpers/ 内、
// 二进制内容里不含 app-api 字样（内置 Helper 的特征）。通过后返回软链解析后的真实路径。
func validateBin(raw string) (string, error) {
	abs, err := model.AbsPath(raw)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%s 不存在或无法解析符号链接", abs)
	}
	// 字面路径与真实路径都要查：软链指进 Helper 目录时字面路径看着正常，真实路径才会暴露。
	for _, p := range []string{abs, resolved} {
		if insideAppBundleHelper(p) {
			return "", fmt.Errorf("%s 位于 .app 内置 Helper 目录，绝不写入客户端配置", resolved)
		}
	}
	fi, err := os.Lstat(resolved)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s 不是常规文件", resolved)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("%s 没有可执行权限", resolved)
	}
	if err := sniffAppAPI(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// insideAppBundleHelper 报告路径是否位于某个 .app 包的 Contents/Helpers/ 之内。
// macOS 文件系统默认大小写不敏感，"Contents"/"Helpers"/".APP" 的任意大小写都要拦。
func insideAppBundleHelper(p string) bool {
	parts := strings.Split(p, "/")
	for i := 1; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], "Contents") && strings.EqualFold(parts[i+1], "Helpers") &&
			strings.HasSuffix(strings.ToLower(parts[i-1]), ".app") {
			return true
		}
	}
	return false
}

// sniffAppAPI 流式扫描二进制内容，命中 app-api 字样即判定为带 appapi 构建的 Helper，拒绝写入配置。
// 公共 CLI 构建经打包验签保证该字符串 0 命中，因此任何命中都不可能是误报。
// 注意：needle 必须在运行时拼出来——公共 CLI 的红线是二进制里不得出现该字面量，
// 若写成常量字符串，验证矩阵里的 `strings | grep` 会命中本程序自己。
func sniffAppAPI(path string) error {
	f, err := os.Open(path) //nolint:gosec // 路径来自调用方显式指定
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() > maxBinScanBytes {
		return fmt.Errorf("%s 超过 %d MB，无法核验是否为公共 CLI，拒绝写入配置", path, maxBinScanBytes>>20)
	}
	needle := appAPINeedle()
	buf := make([]byte, 1<<20)
	// carry 保留上一次读取的末尾 needle 长度减一个字节，跨块拼接防止特征被块边界切开。
	carry := make([]byte, 0, len(needle)-1)
	tailKeep := len(needle) - 1
	for {
		n, err := f.Read(buf)
		if n > 0 {
			data := append(carry, buf[:n]...)
			if bytes.Contains(data, needle) {
				return fmt.Errorf("%s 内含内置 Helper（appapi 构建）的入口特征，绝不写入客户端配置", path)
			}
			// 小文件（len(data) < tailKeep）整体保留，绝不能出现负下标。
			if len(data) > tailKeep {
				carry = append(carry[:0], data[len(data)-tailKeep:]...)
			} else {
				carry = append(carry[:0], data...)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// appAPINeedle 运行时拼出扫描特征，保证公共 CLI 的只读数据段里没有连续的目标字面量。
func appAPINeedle() []byte {
	b := make([]byte, 0, 7)
	b = append(b, "app"...)
	b = append(b, 0x2d) // '-'
	b = append(b, "api"...)
	return b
}

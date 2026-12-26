// Package runtime is the "runtime" subcommand: publish this binary to its
// runtime directory, keep the stable `current` pointer, and report which
// connection files point where — backed by the shared kit implementation
// (no Python).
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/oekit/pkg/cli"

	kitint "github.com/yi-nology/jumpserver-kit/pkg/integrations"
)

// defaultServerName is what this plane's entry is called in the MCP config
// (a deployment convention — not the binary name).
const defaultServerName = "jms-exec"

const usage = `用法：runtime <publish|status|point> [flags]

  publish   把二进制发布到运行时目录：落进**新的**时间戳目录（不覆盖旧的），起得来才把
            稳定指针 current 换靶过去，再清理没人指向的旧副本
  status    谁指着哪个版本、指向的二进制还在不在（有 MISSING ⇒ 退出码 1）
  point     把 current 指到一个**已有**的时间戳目录（回滚 / 首次采用）

  publish 的参数：
    --from <二进制>        要发布的二进制，默认就是本程序自己
    --repoint <连接文件>   顺手把文件里跟随本服务的条目指到新版本（正主条目用 --server 指定）
    --env KEY=VALUE        启动自检时注入（可重复）；默认沿用连接文件里那个条目的 env
    --keep N               保留最近几份旧副本（默认 3；至少 1 —— 0 不是「不保留」）
    --launch-timeout 15s   启动自检等应答的上限（必须大于 0）
  三个子命令通用：
    --json                 结论以 JSON 交给 stdout，人的进度行走 stderr（给发版链读）
    --root <目录>          运行时根，默认 $JMS_RUNTIME_ROOT 或 ~/.local/<二进制名>-runtime
    --mcp-config <文件>    正牌连接文件，默认 $JMS_MCP_CONFIG 或 ~/.minimax/mcp.json
    --server <条目名>      正主条目的名字，默认 $JMS_MCP_SERVER 或 jms-exec

  退出码：0 做成了；1 没做成（新二进制没起来 / 有 MISSING / 连接文件没迁成 —— 最后这种
          stdout 上仍有 JSON，repoint_error 是原因，新版本身已经发布）；2 用法错误。

连接文件指向 current 的，发版后不用改；指向时间戳目录的，是钉死的那一版。
`

// Run dispatches runtime <publish|status|point> [flags].
func Run(_ context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：runtime <publish|status|point> [flags]（runtime --help 查看说明）")
		return cli.ExitUsage
	}
	code, err := dispatch(args[0], args[1:], stdout, stderr)
	if err != nil {
		var reported *alreadyReported
		if errors.As(err, &reported) {
			if errors.Is(reported.err, flag.ErrHelp) {
				return cli.ExitOK
			}
			return cli.ExitUsage // flag 包已经把原因和用法打到 stderr 了，别打第二遍
		}
		var ue *kitint.UsageError
		if errors.As(err, &ue) {
			fmt.Fprintf(stderr, "用法错误：%v\n", err)
			return cli.ExitUsage
		}
		fmt.Fprintf(stderr, "错误：%v\n", err)
		return cli.ExitError
	}
	return code
}

// dispatch 按子命令分发。
func dispatch(sub string, rest []string, stdout, stderr io.Writer) (int, error) {
	switch sub {
	case "publish":
		return runPublish(rest, stdout, stderr)
	case "status":
		return runStatus(rest, stdout, stderr)
	case "point":
		return runPoint(rest, stdout, stderr)
	case "--help", "-h", "help":
		fmt.Fprint(stdout, usage)
		return cli.ExitOK, nil
	default:
		fmt.Fprintf(stderr, "未知 runtime 子命令 %q\n", sub)
		return cli.ExitUsage, nil
	}
}

// alreadyReported 是 flag 包自己的解析错误：它已经把原因（连同用法）写到
// FlagSet 的输出里了。用法错误是退出码 2，不是 1。
type alreadyReported struct{ err error }

func (e *alreadyReported) Error() string { return e.err.Error() }

// parse 解析旗标；flag 包的错误包成「已经说过话的」。
func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return &alreadyReported{err}
	}
	return nil
}

func usagef(format string, a ...any) error {
	return &kitint.UsageError{Msg: fmt.Sprintf(format, a...)}
}

type options struct {
	opts   kitint.RuntimeOptions
	asJSON bool
}

// newFlags parses the flags every subcommand shares.
func newFlags(sub string, stderr io.Writer) (*flag.FlagSet, *options) {
	fs := flag.NewFlagSet("runtime "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	c := &options{opts: kitint.RuntimeOptions{BinaryName: binaryName()}}
	fs.StringVar(&c.opts.Root, "root", "", "运行时根（默认 $JMS_RUNTIME_ROOT 或 ~/.local/<二进制名>-runtime）")
	fs.StringVar(&c.opts.MCPConfig, "mcp-config", "", "正牌连接文件（默认 $JMS_MCP_CONFIG 或 ~/.minimax/mcp.json）")
	fs.StringVar(&c.opts.ServerName, "server", "", "正主条目的名字（默认 $JMS_MCP_SERVER 或 "+defaultServerName+"）")
	fs.BoolVar(&c.asJSON, "json", false, "结论以 JSON 交给 stdout，人的进度行走 stderr")
	return fs, c
}

// finish fills what the flags left empty and picks the writer for humans.
func (c *options) finish(stdout, stderr io.Writer) io.Writer {
	if c.opts.ServerName == "" {
		c.opts.ServerName = os.Getenv("JMS_MCP_SERVER")
	}
	if c.opts.ServerName == "" {
		c.opts.ServerName = defaultServerName
	}
	human := stdout
	if c.asJSON {
		human = stderr // stdout 只留那一个 JSON
	}
	c.opts.Stdout = human
	return human
}

// writeJSON hands the result to stdout.
func writeJSON(stdout io.Writer, v any) error {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// binaryName is the name of this binary: it names the runtime root and the
// published file.
func binaryName() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Base(exe)
	}
	return "jumpserver-exec"
}

func runPublish(args []string, stdout, stderr io.Writer) (int, error) {
	fs, c := newFlags("publish", stderr)
	from := fs.String("from", "", "要发布的二进制（默认就是本程序自己）")
	repoint := fs.String("repoint", "", "连接文件：把跟随本服务的条目指到新版本")
	keep := fs.Int("keep", kitint.KeepRuntimes, "保留最近几份旧副本（至少 1）")
	timeout := fs.Duration("launch-timeout", 15*time.Second, "启动自检等应答的上限（大于 0）")
	var envPairs multiFlag
	fs.Var(&envPairs, "env", "启动自检注入的 KEY=VALUE（可重复）")
	if err := parse(fs, args); err != nil {
		return cli.ExitOK, err
	}
	if fs.NArg() > 0 {
		return cli.ExitOK, usagef("publish 不收位置参数（要指定二进制用 --from），收到 %q", fs.Arg(0))
	}
	// 底座把 <=0 当「没给」⇒ 传 0 想表达「不保留 / 不等」的人会静默拿到默认值。
	// 那是骗人：报用法错误。
	if *keep < 1 {
		return cli.ExitOK, usagef("--keep 至少是 1（收到 %d）：0 不是「不保留」", *keep)
	}
	if *timeout <= 0 {
		return cli.ExitOK, usagef("--launch-timeout 要大于 0（收到 %s）", *timeout)
	}
	src := *from
	if src == "" {
		exe, err := os.Executable()
		if err != nil {
			return cli.ExitOK, fmt.Errorf("定位本程序：%w", err)
		}
		src = exe
	}
	c.opts.Keep, c.opts.LaunchTimeout, c.opts.ExtraEnv = *keep, *timeout, envPairs
	human := c.finish(stdout, stderr)
	if *repoint != "" {
		// 启动自检沿用那个条目的 env（服务自己也是从那儿拿的）⇒ 发布之前先读出来：
		// 读不出来就不发布，运行时目录里不留半份。
		var (
			skipped []string
			err     error
		)
		if c.opts.EntryEnv, skipped, err = kitint.EntryEnv(*repoint, c.opts.ServerName); err != nil {
			return cli.ExitOK, err
		}
		if len(skipped) > 0 {
			fmt.Fprintf(human, "  ⚠️ %s 的 env 里 %s 不是字符串：启动自检没带上它（MCP 的 env 值该是字符串）\n",
				c.opts.ServerName, strings.Join(skipped, "、"))
		}
	}
	res, err := kitint.Publish(c.opts, src)
	if err != nil {
		return cli.ExitOK, err
	}
	if *repoint != "" && res.OK {
		// 新二进制没起来就不迁：别把连接文件指向它。
		if res.Repoint, err = kitint.Repoint(kitint.RepointOptions{
			Config: *repoint, ServerName: c.opts.ServerName,
			Binary: res.Binary, Stable: res.Current, Stdout: human,
		}); err != nil {
			// 发布成功（二进制落了盘、current 多半已换靶），只是连接文件没迁成 ——
			// 这**不是**「发布失败」：把状态原样带进结论，下面统一说清楚再退 1。
			res.RepointError, err = err.Error(), nil
		}
	}
	if c.asJSON {
		if err := writeJSON(stdout, res); err != nil {
			return cli.ExitError, err
		}
	}
	switch {
	case !res.OK:
		return cli.ExitError, nil // 原因已经在上面说过了
	case res.RepointError != "":
		fmt.Fprintln(human)
		if res.CurrentPointed {
			fmt.Fprintf(human, "  ⚠️ 新版已经发布、current 已换靶到 %s；但连接文件没迁：%s\n", res.Stamp, res.RepointError)
		} else {
			fmt.Fprintf(human, "  ⚠️ 新版已经发布（current 没换靶：%s）；连接文件也没迁：%s\n", res.CurrentWhy, res.RepointError)
		}
		fmt.Fprintf(human, "     ⇒ 连接文件请手工把跟随条目的 command 改成：%s\n", res.ConnectionPath)
		fmt.Fprintln(human, "     （退出码 1：你要求的事有一件没做成；stdout 的 JSON 里 repoint_error 是原因。）")
		return cli.ExitError, nil
	}
	return cli.ExitOK, nil
}

func runStatus(args []string, stdout, stderr io.Writer) (int, error) {
	fs, c := newFlags("status", stderr)
	if err := parse(fs, args); err != nil {
		return cli.ExitOK, err
	}
	if fs.NArg() > 0 {
		return cli.ExitOK, usagef("status 不收位置参数，收到 %q", fs.Arg(0))
	}
	c.finish(stdout, stderr)
	res, err := kitint.Status(c.opts)
	if err != nil {
		return cli.ExitOK, err
	}
	if c.asJSON {
		if err := writeJSON(stdout, res); err != nil {
			return cli.ExitError, err
		}
	}
	// 退出码 1：有连接文件指着不存在的二进制（下一次启动就是 ENOENT），或有
	// 已知的连接文件读不了（这份清单不完整）。
	if res.Missing > 0 || len(res.Unreadable) > 0 {
		return cli.ExitError, nil
	}
	return cli.ExitOK, nil
}

func runPoint(args []string, stdout, stderr io.Writer) (int, error) {
	fs, c := newFlags("point", stderr)
	// flag 包见到第一个位置参数就停：`point <时间戳> --root X` 得先把位置参数摘出来。
	flagArgs, positional := splitPositional(fs, args)
	if err := parse(fs, flagArgs); err != nil {
		return cli.ExitOK, err
	}
	if len(positional) != 1 {
		return cli.ExitOK, usagef("runtime point <YYYYMMDD-HHMMSS>（恰好一个时间戳目录名，收到 %d 个）", len(positional))
	}
	c.finish(stdout, stderr)
	res, err := kitint.Point(c.opts, positional[0])
	if err != nil {
		return cli.ExitOK, err
	}
	if c.asJSON {
		if err := writeJSON(stdout, res); err != nil {
			return cli.ExitError, err
		}
	}
	return cli.ExitOK, nil
}

// splitPositional 把命令行拆成「旗标（连它们的值）」与「位置参数」，位置参数写在
// 前面还是后面都认；`--` 之后全是位置参数（flag 包自己的规矩，这里保持一致）。
func splitPositional(fs *flag.FlagSet, args []string) (flags, positional []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional = append(positional, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") {
			continue // --flag=value：值已经跟着了
		}
		if f := fs.Lookup(name); f != nil {
			if boolean, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && boolean.IsBoolFlag() {
				continue
			}
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i]) // 这个旗标吃掉下一个 token
		}
	}
	return flags, positional
}

type multiFlag []string

func (m *multiFlag) String() string     { return fmt.Sprint([]string(*m)) }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// Package integrations is the "integrations" subcommand: client install and
// plugin/skill packaging backed by the shared kit implementation (no Python).
package integrations

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/oekit/pkg/cli"

	kitint "github.com/yi-nology/jumpserver-kit/pkg/integrations"
)

// Run dispatches integrations <install|build|octop> [flags].
func Run(_ context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：integrations <install|build|octop> [flags]（integrations --help 查看说明）")
		return cli.ExitUsage
	}
	sub, rest := args[0], args[1:]
	var err error
	switch sub {
	case "install":
		err = runInstall(rest, stdout, stderr)
	case "build":
		err = runBuild(rest, stdout, stderr)
	case "octop":
		err = runOctop(rest, stdout, stderr)
	case "--help", "-h", "help":
		fmt.Fprint(stdout, `用法：integrations <install|build|octop> [flags]

  install   把本服务合并进 AI 客户端配置（默认 dry-run，--write 落盘）
  build     组装 ZCode / CodeBuddy / MiniMax / WorkBuddy / 豆包插件与技能包
  octop     组装 Octop skill 插件（管理面另含专家包）与私有市场素材

各子命令加 --help 查看参数；--manifest 默认 ./integrations/server.json。
`)
		return cli.ExitOK
	default:
		fmt.Fprintf(stderr, "未知 integrations 子命令 %q\n", sub)
		return cli.ExitUsage
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cli.ExitOK
		}
		var ue *kitint.UsageError
		if errors.As(err, &ue) {
			fmt.Fprintf(stderr, "用法错误：%v\n", err)
			return cli.ExitUsage
		}
		fmt.Fprintf(stderr, "错误：%v\n", err)
		return cli.ExitError
	}
	return cli.ExitOK
}

func loadManifest(path string) (*kitint.Manifest, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fmt.Errorf("resolve --manifest: %w", err)
	}
	m, err := kitint.LoadManifest(abs)
	if err != nil {
		return nil, "", err
	}
	return m, filepath.Dir(filepath.Dir(abs)), nil
}

func runInstall(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("integrations install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var clients multiFlag
	fs.Var(&clients, "client", "目标客户端（可重复：zcode / minimax / codebuddy / qoder / mimo）")
	manifestPath := fs.String("manifest", filepath.Join("integrations", "server.json"), "integrations/server.json 路径")
	configPath := fs.String("config", "", "覆盖默认配置文件路径（只允许一个 --client）")
	scope := fs.String("scope", "project", "codebuddy 作用域：project / user / local")
	transport := fs.String("transport", "stdio", "传输类型：stdio / http")
	url := fs.String("url", "", "堡垒机地址（stdio 的 JUMPSERVER_URL）")
	httpURL := fs.String("http-url", "http://127.0.0.1:8732/mcp", "serve http 的 /mcp 地址")
	tokenEnv := fs.String("token-env", "", "stdio 凭据所在环境变量（默认取 server.json 的 token_env）")
	httpTokenEnv := fs.String("http-token-env", "JMS_HTTP_TOKEN", "HTTP Bearer 所在环境变量")
	binary := fs.String("binary", "", "本服务二进制路径（默认 <仓根>/bin/<binary_name>）")
	write := fs.Bool("write", false, "真正落盘（默认 dry-run）")
	mimoSkills := fs.String("mimo-skills-root", "", "mimo: 技能安装根（默认 ~/.config/mimocode/skills）")
	mimoExt := fs.String("mimo-extensions", "", "mimo: 扩展注册表路径（传空串跳过登记）")
	mimoRuntime := fs.String("mimo-runtime-root", "", "mimo: 二进制运行目录根（默认 ~/.local/<binary_name>-mimo-runtime）")
	var envPairs multiFlag
	fs.Var(&envPairs, "env", "额外 stdio 环境变量 KEY=VALUE（可重复）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	m, root, err := loadManifest(*manifestPath)
	if err != nil {
		return err
	}
	return kitint.Install(kitint.InstallOptions{
		Manifest: m, Root: root, Clients: clients, ConfigPath: *configPath,
		Scope: *scope, Transport: *transport, URL: *url, HTTPURL: *httpURL,
		TokenEnv: *tokenEnv, HTTPTokenEnv: *httpTokenEnv, Binary: *binary,
		Env: envPairs, Write: *write,
		MimoSkillsRoot: *mimoSkills, MimoExtensions: *mimoExt, MimoRuntimeRoot: *mimoRuntime,
		Stdout: stdout,
	})
}

func runBuild(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("integrations build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifestPath := fs.String("manifest", filepath.Join("integrations", "server.json"), "integrations/server.json 路径")
	binary := fs.String("binary", "", "本服务二进制路径（默认 <仓根>/bin/<binary_name>）")
	out := fs.String("out", "", "产物目录（默认 integrations/dist）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	m, root, err := loadManifest(*manifestPath)
	if err != nil {
		return err
	}
	bin := *binary
	if bin == "" {
		bin = filepath.Join(root, "bin", m.BinaryName)
	}
	return kitint.Build(kitint.BuildOptions{
		Manifest: m, Root: root, Binary: bin, Out: *out, Stdout: stdout,
	})
}

func runOctop(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("integrations octop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifestPath := fs.String("manifest", filepath.Join("integrations", "server.json"), "integrations/server.json 路径")
	origin := fs.String("download-origin", "http://127.0.0.1:9000", "安装包源站（对应 OCTOP_MARKET_REMOTE_ORIGIN）")
	out := fs.String("out", "", "产物根目录（默认 ./bin/octop-market）")
	execSkills := fs.String("exec-skills", "", "执行面 skills/ 路径（默认 ../jumpserver-exec/skills）")
	noExec := fs.Bool("no-exec-skills", false, "专家包里不带执行面技能")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, root, err := loadManifest(*manifestPath)
	if err != nil {
		return err
	}
	return kitint.BuildOctop(kitint.OctopOptions{
		Root: root, DownloadOrigin: *origin, Out: *out,
		ExecSkills: *execSkills, NoExecSkills: *noExec, Stdout: stdout,
	})
}

type multiFlag []string

func (m *multiFlag) String() string { return fmt.Sprint([]string(*m)) }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

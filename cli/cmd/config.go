// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/config"
	"github.com/contful/contful/cli/internal/output"
)

// newConfigCmd contful config get|set|list（PRD §8.1）。
//
// 这三个子命令**不**走凭据解析：还没配好 token 时也要能读 / 改配置。
func newConfigCmd(a *appCtx) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "读写本地配置（base_url / token / site_id / output）",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return c.Help()
		},
	}
	cmd.AddCommand(
		newConfigGetCmd(a),
		newConfigSetCmd(a),
		newConfigListCmd(a),
	)
	return cmd
}

// newConfigGetCmd contful config get <key>
func newConfigGetCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "get <key>",
		Short: "读取某个配置项",
		Long:  "支持的 key：" + strings.Join(config.Keys(), ", "),
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runConfigGet(a, args[0])
		},
	}
}

// newConfigSetCmd contful config set <key> <value>
func newConfigSetCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "写入某个配置项",
		Long: "支持的 key：" + strings.Join(config.Keys(), ", ") +
			"\noutput 只能是 table 或 json。",
		Args: exactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			return runConfigSet(a, args[0], args[1])
		},
	}
}

// newConfigListCmd contful config list
func newConfigListCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出全部配置（敏感项脱敏）",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runConfigList(a)
		},
	}
}

// configGetResult config get 的 JSON 形态。
type configGetResult struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// configEntry config list 的一行。
type configEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// configListResult config list 的 JSON 形态。
type configListResult struct {
	Path    string        `json:"path"`
	Entries []configEntry `json:"entries"`
}

// Tabular 实现 output.Tabular（table 模式）。
func (r *configListResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Entries))
	for _, e := range r.Entries {
		rows = append(rows, []string{e.Key, e.Value})
	}
	return []string{"KEY", "VALUE"}, rows
}

// runConfigGet 读单个配置项。
func runConfigGet(a *appCtx, key string) error {
	file, err := a.loadFile()
	if err != nil {
		return err
	}
	value, err := file.Get(key)
	if err != nil {
		return output.UsageErrorf("%v", err)
	}
	mode, err := a.fileMode()
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return output.Render(a.out, configGetResult{Key: key, Value: value}, mode)
	}
	return output.Render(a.out, value, mode)
}

// runConfigSet 写单个配置项。
func runConfigSet(a *appCtx, key, value string) error {
	file, err := a.loadFile()
	if err != nil {
		return err
	}
	if err := file.Set(key, value); err != nil {
		return output.UsageErrorf("%v", err)
	}
	if err := a.saveFile(file); err != nil {
		return err
	}
	a.cred = nil
	a.client = nil
	a.raw = nil
	mode, err := a.fileMode()
	if err != nil {
		return err
	}
	shown := value
	if isSecretKey(key) {
		shown = output.Mask(value)
	}
	if mode == output.ModeJSON {
		return output.Render(a.out, configGetResult{Key: key, Value: shown}, mode)
	}
	return output.Render(a.out, fmt.Sprintf("%s = %s", key, shown), mode)
}

// runConfigList 列出全部配置（敏感项脱敏）。
func runConfigList(a *appCtx) error {
	file, err := a.loadFile()
	if err != nil {
		return err
	}
	result := &configListResult{Path: a.configPath}
	for _, key := range config.Keys() {
		value, err := file.Get(key)
		if err != nil {
			return output.UsageErrorf("%v", err)
		}
		if isSecretKey(key) {
			value = output.Mask(value)
		}
		if value == "" {
			value = "(unset)"
		}
		result.Entries = append(result.Entries, configEntry{Key: key, Value: value})
	}
	mode, err := a.fileMode()
	if err != nil {
		return err
	}
	if mode == output.ModeTable {
		fmt.Fprintf(a.out, "配置文件：%s\n", a.configPath)
	}
	return output.Render(a.out, result, mode)
}

// isSecretKey 敏感配置项（展示时脱敏）。
func isSecretKey(key string) bool {
	switch key {
	case "token", "access_token", "refresh_token":
		return true
	default:
		return false
	}
}

// fileMode 不依赖凭据的输出模式（config 子命令用）。
func (a *appCtx) fileMode() (output.Mode, error) {
	raw := firstNonEmptyStr(a.flags.Output, a.env.Output)
	if a.flags.JSON {
		raw = config.OutputJSON
	}
	if raw == "" {
		if file, err := a.loadFile(); err == nil {
			raw = file.Output
		}
	}
	return output.ParseMode(raw)
}

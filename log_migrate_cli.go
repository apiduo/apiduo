package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/joho/godotenv"
)

// runLogMigrateCLI 处理 `new-api log-migrate <prepare|status>`，用于 ClickHouse
// 日志表事件键迁移的在线准备；它不会启动网关、后台任务或日志写入器。
func runLogMigrateCLI(args []string) int {
	usage := func() int {
		fmt.Fprintln(os.Stderr, "usage: new-api log-migrate <prepare|status>")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	command := strings.TrimSpace(args[0])
	if command != "prepare" && command != "status" {
		return usage()
	}
	_ = godotenv.Load(".env")
	common.InitEnv()
	logger.SetupLogger()
	if err := model.InitClickHouseLogMigrationCLI(); err != nil {
		fmt.Fprintln(os.Stderr, "log-migrate: "+err.Error())
		return 1
	}
	if command == "status" {
		status, err := model.DescribeClickHouseLogMigrationStatus()
		if err != nil {
			fmt.Fprintln(os.Stderr, "log-migrate status: "+err.Error())
			return 1
		}
		fmt.Print(status)
		return 0
	}
	err := model.PrepareClickHouseLogMigration(func(line string) {
		fmt.Println("[log-migrate] " + line)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "log-migrate prepare: "+err.Error())
		return 1
	}
	fmt.Println("[log-migrate] prepare complete")
	return 0
}

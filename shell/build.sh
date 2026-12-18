#!/bin/bash

# Copyright © 2026-present reepu.com
# SPDX-License-Identifier: Apache-2.0

# =============================================================================
# Contful 本地构建脚本
# =============================================================================
#
# 用法:
#   ./shell/build.sh              # 构建所有（前端 + Console + Open API + CLI）
#   ./shell/build.sh console      # 构建 Console 镜像（Admin API + 前端）
#   ./shell/build.sh openapi      # 构建 Open API 镜像
#   ./shell/build.sh cli          # 构建 CLI（contful / MCP Server，v1.9.0）
#
# 构建参数:
#   DB_TYPE=postgresql  # PostgreSQL（默认）
#
# 示例:
#   ./shell/build.sh                        # 构建所有（PostgreSQL 版本）
#
# 构建产物:
#   build/admin    - Admin API 二进制
#   build/openapi  - Open API 二进制
#   build/contful  - CLI + MCP Server 二进制（v1.9.0；`./shell/itest_v1.9.sh` 默认用它）
#   console/dist/         - 前端静态文件
#
# =============================================================================

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

# 路径配置
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"
ADMIN_DIR="$PROJECT_DIR/admin"
OPENAPI_DIR="$PROJECT_DIR/openapi"
CONSOLE_DIR="$PROJECT_DIR/console"
CLI_DIR="$PROJECT_DIR/cli"
BUILD_DIR="$PROJECT_DIR/build"

# 数据库类型（默认 PostgreSQL）
DB_TYPE="${DB_TYPE:-postgresql}"

# =============================================================================
# 辅助函数
# =============================================================================

log_info() {
    echo -e "${BLUE}[INFO]${NC} $1"
}

log_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# 检查命令是否存在
check_command() {
    if ! command -v $1 &> /dev/null; then
        log_error "$1 未安装"
        exit 1
    fi
}

# =============================================================================
# 构建函数
# =============================================================================

# 构建前端
build_frontend() {
    log_info "构建 Console 前端..."

    # 子 shell：不改变脚本其余构建步骤的工作目录
    (
        cd "$CONSOLE_DIR" || exit 1

        if [ ! -d "node_modules" ]; then
            log_info "安装前端依赖..."
            # 与 CI / Dockerfile 对齐：有 yarn.lock 时优先 yarn，避免改写/新增 package-lock.json
            if command -v yarn >/dev/null 2>&1 && [ -f yarn.lock ]; then
                yarn install
            else
                npm install
            fi
        fi

        if command -v yarn >/dev/null 2>&1 && [ -f yarn.lock ]; then
            yarn build
        else
            npm run build
        fi
    )

    if [ -d "$CONSOLE_DIR/dist" ]; then
        log_success "前端构建完成: $CONSOLE_DIR/dist"
    else
        log_error "前端构建失败"
        exit 1
    fi
}

# 构建 Console（Admin API + 前端）
build_console() {
    log_info "构建 Console (DB_TYPE=$DB_TYPE)..."

    # 先构建前端
    build_frontend
    echo ""

    # 创建构建目录
    mkdir -p "$BUILD_DIR"

    # 构建 Admin API（版本号：LIVE_VERSION > git describe > dev）
    local ver="${LIVE_VERSION:-$(git -C "$PROJECT_DIR" describe --tags --always --dirty 2>/dev/null || echo dev)}"
    cd "$ADMIN_DIR"
    go build -tags="${DB_TYPE}" -ldflags="-s -w -X 'github.com/contful/contful/admin/internal/cmd.Version=${ver}'" -o "$BUILD_DIR/admin" .

    if [ -f "$BUILD_DIR/admin" ]; then
        log_success "Console 构建完成"
    else
        log_error "Console 构建失败"
        exit 1
    fi
}

# 构建 Open API
build_openapi() {
    log_info "构建 Open API (DB_TYPE=$DB_TYPE)..."

    mkdir -p "$BUILD_DIR"

    cd "$OPENAPI_DIR"
    go build -tags="${DB_TYPE}" -ldflags="-s -w" -o "$BUILD_DIR/openapi" .

    if [ -f "$BUILD_DIR/openapi" ]; then
        log_success "Open API 构建完成: $BUILD_DIR/openapi"
    else
        log_error "Open API 构建失败"
        exit 1
    fi
}

# 构建 CLI（contful，含 MCP Server；v1.9.0）
#
# CLI 是独立 Go module（cli/go.mod，与 pkg/api 用 replace 走仓库内相对路径），
# 所以不带 DB_TYPE build tag、也不依赖 admin/openapi 的构建产物 —— 必须在 cli/ 目录里构建。
build_cli() {
    log_info "构建 CLI（contful + MCP Server）..."

    mkdir -p "$BUILD_DIR"

    # 子 shell 里 cd：不改变本脚本其余构建步骤的工作目录
    (cd "$CLI_DIR" && go build -ldflags="-s -w" -o "$BUILD_DIR/contful" .)

    if [ -f "$BUILD_DIR/contful" ]; then
        log_success "CLI 构建完成: $BUILD_DIR/contful"
    else
        log_error "CLI 构建失败"
        exit 1
    fi
}

# 构建所有
build_all() {
    log_info "开始构建 Contful..."
    log_info "数据库类型: $DB_TYPE"
    echo ""

    build_console
    echo ""

    build_openapi
    echo ""

    build_cli
    echo ""

    log_success "所有构建完成！"
    echo ""
    echo "产物位置:"
    echo "  - Console 前端: $CONSOLE_DIR/dist"
    echo "  - Admin API:     $BUILD_DIR/admin"
    echo "  - Open API:      $BUILD_DIR/openapi"
    echo "  - CLI / MCP:     $BUILD_DIR/contful"
}

# =============================================================================
# 主逻辑
# =============================================================================

show_help() {
    echo "Contful 本地构建脚本"
    echo ""
    echo "用法: $0 [命令] [选项]"
    echo ""
    echo "命令:"
    echo "  console   构建 Console（Admin API + 前端）"
    echo "  openapi   构建 Open API"
    echo "  cli       构建 CLI（contful / MCP Server，v1.9.0）"
    echo "  all       构建所有（默认）"
    echo ""
    echo "环境变量:"
    echo "  DB_TYPE   数据库类型 (postgresql=PostgreSQL)"
    echo "            默认值: postgresql"
    echo "  LIVE_VERSION  显式版本号（默认取 git describe --tags，否则 dev）"
    echo ""
    echo "示例:"
    echo "  $0                        # 构建所有（PostgreSQL 版本）"
    echo "  $0 console                # 仅构建 Console"
    echo ""
}

main() {
    cd "$PROJECT_DIR"

    # 创建构建目录
    mkdir -p "$BUILD_DIR"

    case "${1:-}" in
        console)
            check_command go
            build_console
            ;;
        openapi)
            check_command go
            build_openapi
            ;;
        cli)
            check_command go
            build_cli
            ;;
        all|"")
            check_command go
            check_command node
            check_command npm
            build_all
            ;;
        help|--help|-h)
            show_help
            ;;
        *)
            log_error "未知命令: $1"
            show_help
            exit 1
            ;;
    esac
}

main "$@"

# Contful

> 🏠 [ルートに戻る](../README.md) &nbsp;|&nbsp; 🇨🇳 [简体中文](README_zh-CN.md) &nbsp;|&nbsp; 🇭🇰 [繁體中文](README_zh-TW.md) &nbsp;|&nbsp; 🇺🇸 [English](README_en.md) &nbsp;|&nbsp; 🇰🇷 [한국어](README_ko.md) &nbsp;|&nbsp; 🇯🇵 [日本語](README_ja.md) &nbsp;|&nbsp; 🇪🇸 [Español](README_es.md) &nbsp;|&nbsp; 🇧🇷 [Português](README_pt.md) &nbsp;|&nbsp; 🇷🇺 [Русский](README_ru.md) &nbsp;|&nbsp; 🇮🇷 [فارسی](README_fa.md)

オープンソースのHeadless CMS、マルチサイト管理に対応しています。

## 機能

- **コンテンツモデリング**：コンテンツモデル（コレクション / シングル）+ 13 種類のフィールドタイプ（テキスト、リッチテキスト、数値、真偽値、日付、日時、メール、URL、JSON、列挙、**リレーション**、メディア、パスワード）。フィールドはデフォルト値、検証、条件表示、ドラッグ＆ドロップ並び替えに対応
- **リレーション**：`relation` フィールドはモデルを跨いで単一/複数選択可能。REST と GraphQL の両方で参照先エントリの概要を 1 回の読み込みで展開（`?populate=`、1 ホップ、最大 5 フィールド）し、逆参照の検索とカスケード削除保護を提供
- **公開フロー**：下書き / 公開済み / アーカイブの 3 状態ステートマシン。「公開」境界を跨ぐ書き込みは `entry:publish` 権限で制御。予約公開/予約非公開、一括公開/一括非公開/一括削除に対応
- **メディアライブラリ**：フォルダツリー、画像サイズ検出、5 種類のストレージドライバ（ローカル / S3 / 阿里雲 OSS / テンセント COS / 華為雲 OBS）
- **権限**：RBAC ロール + 10 グループ 27 項目の細粒度権限、権限メタデータは管理画面から保守可能、フロントエンドのルートレベルガード
- **セキュリティ**：JWT デュアルトークン、ログインパスワードの非対称暗号化 + 一度きりのリプレイ防止、MFA（TOTP + リカバリーコード）、`crypto_mode` で国際アルゴリズム（RSA/SHA-256/AES-256-GCM）と中国国産暗号（SM2/SM3/SM4-GCM）を切替、ログインレート制限、データ整合性署名
- **オープン機能**：Open API は REST コンテンツ読み取り（**現在は読み取り専用**）と **GraphQL**（コンテンツモデルから動的にスキーマを生成）を提供。API トークン（サイト単位で発行、有効期限、失効・再発行が可能）。Webhook 通知（`content.*` 5 種イベント、HMAC 署名、失敗時リトライ）
- **マルチサイト**：1 インスタンスで複数サイトを管理。コンテンツ / メディア / トークン / 監査はサイト単位で分離（`X-Site-ID`）、サイト別のロケールとタイムゾーン
- **多言語**：管理画面は 9 言語（中/英/日/韓/西/葡/露/ペルシャ/仏）、エントリは locale マーカーを保持
- **運用**：システム設定センター（キーと値 + 型 + 公開/システムフラグ）、サイト / モデル単位のキャッシュ無効化、ダッシュボード統計、Admin の `/health` + `/ready`

## 技術スタック

| レイヤー | 技術 |
|---------|------|
| バックエンド | Go 1.27 / Gin / GORM |
| フロントエンド | Vue 3.5 / TDesign / Vite 8 |
| データベース | PostgreSQL 18 |
| キャッシュ | Valkey 9 |

## プロジェクト構造

```
contful/
├── admin/            # Admin API サービス（:9080）
├── openapi/          # Open API サービス（:8080）
├── console/          # Vue 3 コンソール（:3000）
├── db/               # データベース初期化スクリプト（init_pg.sql：DDL + シードデータ）
├── docker/           # Docker 設定（Dockerfile + docker-compose.yaml）
├── shell/            # ビルドスクリプト
├── build/            # ビルド成果物（.gitignore）
├── logs/             # ログファイル（.gitignore）
└── uploads/          # ユーザーアップロード（.gitignore）
```

## クイックスタート

### デフォルトアカウント

初回デプロイ後に以下の認証情報で管理ダッシュボードにログインしてください：

| フィールド | 値 |
|----------|-----|
| メールアドレス | `admin@contful.com` |
| パスワード | `contful@com` |

> ⚠️ **セキュリティ注意**: 初回ログイン後、必ずパスワードを変更してください。

### 前提条件

- PostgreSQL 18
- Valkey 9+
- Go 1.27+
- Node.js 24+

### 方法1：Docker デプロイ

```bash
# 1. イメージをビルド（contful/ ディレクトリで実行）
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-amd64-latest .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-amd64-latest .

# 2. 設定ファイルを編集
#    - conf/console.yaml   # Console サービス設定
#    - conf/openapi.yaml   # Open API サービス設定
#    デフォルト値が事前設定済みのため、DBパスワードなどの機密情報のみ変更

# 3. サービスを起動
docker-compose -f docker/docker-compose.yaml up -d

# アクセス
#   管理ダッシュボード:  http://localhost         (Console + Admin API)
#   Open API:          http://localhost:8080/   (直接接続)
```

> **補足**: ビルドコマンドは `contful/` ディレクトリで実行し、現在のディレクトリをビルドコンテキストとします。

### 方法2：ローカル開発

```bash
# 1. 環境変数設定をコピー
cp .env.example .env

# 2. データベースとキャッシュを起動（リモートまたはDockerローカルを使用）
docker run -d --name contful-postgres -p 5432:5432 -e POSTGRES_PASSWORD=xxx postgres:18-alpine
docker run -d --name contful-redis -p 6379:6379 redis:7-alpine

# 2. データベースを初期化
psql -h <host> -U <user> -d contful -f db/init_pg.sql


# 3. ビルド
./shell/build.sh

# 4. サービスを起動
./shell/dev.sh start

# アクセス
#   管理ダッシュボード:  http://localhost:3000   (Console + Admin API :9080)
#   Open API:          http://localhost:8080/
```

### 方法3：個別に起動

```bash
# ビルド
./shell/build.sh console    # Console をビルド（Admin API + フロントエンド）
./shell/build.sh openapi    # Open API をビルド

# 特定のサービスを起動
./shell/dev.sh logs admin   # Admin API ログを確認
./shell/dev.sh status       # サービス状態を確認
./shell/dev.sh stop         # 全サービスを停止
```

## スクリプト一覧

| スクリプト | 用途 |
|----------|------|
| `./shell/build-image.sh` | Docker イメージをビルド（デプロイ用） |
| `./shell/build.sh` | ローカルコンパイル（build/ ディレクトリに出力） |
| `./shell/dev.sh` | ローカル開発起動（コンパイル + 実行） |

### ビルド引数

```bash
# PostgreSQL バージョン（デフォルト）
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-amd64-latest .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-amd64-latest .


# ARM64 プラットフォーム
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-arm64-latest --platform linux/arm64 .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-arm64-latest --platform linux/arm64 .
```

> **注意**: ビルドコマンドは `contful/` ディレクトリで実行します。`--platform` でクロスコンパイルする場合、`TARGETOS` と `TARGETARCH` は自動的に設定されます。

## サービス一覧

| サービス | ポート | 説明 |
|---------|--------|------|
| Console | 3000 | Vue 管理ダッシュボード（開発モード）/ 80（Docker） |
| Admin API | 9080 | 管理ダッシュボード API |
| Open API | 8080 | コンテンツ API（REST + GraphQL、**現在は読み取り専用**）、水平スケール対応 |

## サイトデフォルト設定

新規サイトが作成されると、以下のデフォルト設定が自動的に書き込まれます（`contful_system_config` テーブルに保存）：

| 設定キー | デフォルト値 | 説明 |
|---------|------------|------|
| `storage.driver` | `local` | ストレージドライバー：`local` / `oss` / `cos` / `obs` / `s3` |
| `storage.local.root` | `uploads` | ローカルストレージルートディレクトリ |
| `storage.local.base_url` | `/uploads` | ローカルストレージアクセスパス |
| `integrity.enabled` | `false` | データ完全性署名を有効にするか（HMAC-SHA256） |
| `integrity.algorithm` | `HMAC-SHA256` | 署名アルゴリズム |
| `integrity.signing_key` | _(空) | 署名鍵、AES-256-GCM で暗号化保存；`integrity.enabled=true` の場合自動生成 |

> **ヒント**: 機密設定（`integrity.signing_key` など）は `CONTFUL_CONFIG_MASTER_KEY` 環境変数で暗号化されて保存されます。
> 本番環境では、マスターキーとして32バイトのランダム文字列を設定してください：
> ```bash
> openssl rand -hex 32
> ```

## ドキュメント

- [クイックスタート](https://contful.com/guide/quickstart)
- [デプロイメントガイド](https://contful.com/guide/deploy/)
- [アーキテクチャ概要](https://contful.com/guide/architecture/overview)
- [Admin API リファレンス](https://contful.com/api/admin-api/overview)
- [Open API リファレンス](https://contful.com/api/open-api/overview)
- [コントリビューションガイド](https://contful.com/about/developers)
- [リリースノート](https://contful.com/guide/changelog)

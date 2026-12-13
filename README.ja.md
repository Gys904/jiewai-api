<p align="right">
    <a href="./README.md">中文</a> | <a href="./README.en.md">English</a> | <strong>日本語</strong>
</p>

<div align="center">

# Jiewai API

_標準の OpenAI API 形式で大規模言語モデルにアクセスできます。_

</div>

<p align="center">
  <a href="#デプロイメント">デプロイ</a>
  ·
  <a href="#バージョンとアップグレード">バージョンとアップグレード</a>
  ·
  <a href="#使用方法">使用方法</a>
  ·
  <a href="#faq">FAQ</a>
  ·
  <a href="#関連プロジェクト">関連プロジェクト</a>
</p>

## 特徴
1. 複数の大型モデルをサポート:
   + [x] [OpenAI ChatGPT シリーズモデル](https://platform.openai.com/docs/guides/gpt/chat-completions-api) ([Azure OpenAI API](https://learn.microsoft.com/en-us/azure/ai-services/openai/reference) をサポート)
   + [x] [Anthropic Claude シリーズモデル](https://anthropic.com)
   + [x] [Google PaLM2/Gemini シリーズモデル](https://developers.generativeai.google)
   + [x] [Baidu Wenxin Yiyuan シリーズモデル](https://cloud.baidu.com/doc/WENXINWORKSHOP/index.html)
   + [x] [Alibaba Tongyi Qianwen シリーズモデル](https://help.aliyun.com/document_detail/2400395.html)
   + [x] [Zhipu ChatGLM シリーズモデル](https://bigmodel.cn)
2. **ロードバランシング**による複数チャンネルへのアクセスをサポート。
3. ストリーム伝送によるタイプライター的効果を可能にする**ストリームモード**に対応。
4. **マルチマシンデプロイ**に対応。[詳細はこちら](#マルチマシンデプロイ)を参照。
5. トークンの有効期限や使用回数を設定できる**トークン管理**に対応しています。
6. **バウチャー管理**に対応しており、バウチャーの一括生成やエクスポートが可能です。バウチャーは口座残高の補充に利用できます。
7. **チャンネル管理**に対応し、チャンネルの一括作成が可能。
8. グループごとに異なるレートを設定するための**ユーザーグループ**と**チャンネルグループ**をサポートしています。
9. チャンネル**モデルリスト設定**に対応。
10. **クォータ詳細チェック**をサポート。
11. **ユーザー招待報酬**をサポートします。
12. 米ドルでの残高表示が可能。
13. 新規ユーザー向けのお知らせ公開、リチャージリンク設定、初期残高設定に対応。
14. 豊富な**カスタマイズ**オプションを提供します:
    1. システム名、ロゴ、フッターのカスタマイズが可能。
    2. HTML と Markdown コードを使用したホームページとアバウトページのカスタマイズ、または iframe を介したスタンドアロンウェブページの埋め込みをサポートしています。
15. システム・アクセストークンによる管理 API アクセスをサポートする。
16. Cloudflare Turnstile によるユーザー認証に対応。
17. ユーザー管理と複数のユーザーログイン/登録方法をサポート:
    + 電子メールによるログイン/登録とパスワードリセット。
    + GitHub と Google によるログインおよびアカウント連携。管理画面で公開サイトの URL と各サービスの OAuth 認証情報を設定し、それぞれ `/oauth/github` と `/oauth/google` をコールバック先として登録してください。
18. 他の主要なモデル API が利用可能になった場合、即座にサポートし、カプセル化する。

## バージョンとアップグレード

Jiewai API のバージョンは、プロジェクトのルートにある [VERSION](./VERSION) で一元管理します。Go バイナリの `--version`、フロントエンドの本番ビルド、Dockerfile はこの値を参照します。

Docker ワークフローは、プッシュした正式版の `vX.Y.Z` タグが `VERSION` と完全に一致する場合に限り、`linux/amd64` イメージを `ghcr.io/<owner>/<repo>:<version>` にプッシュします。手動の `workflow_dispatch` はビルドの検証のみを行います。リリース手順は中国語版 README の [バージョンとアップグレード](./README.md#版本与升级) を参照してください。

タグのプッシュではイメージを公開します。オンライン更新用のバイナリ、チェックサム、マニフェストを公開するには、対応する正式版を [GitHub Releases](https://github.com/Gys904/jiewai-api/releases) で公開してください。アップロードに失敗した場合は、元のビルド成果物を使って失敗したアップロードジョブを再実行してください。公開済みのパッケージを上書きしたり、不足ファイルを補うために再ビルドしたりしないでください。

管理者は「システム設定 → ログとメンテナンス」で更新を確認できます。`linux/amd64` イメージでは、インストール用マニフェストがランチャーと互換な新しい正式版だけをオンライン更新できます。処理中のリクエストと決済の完了を待ち、完了または引き継ぎが時間内にできなければ現在の版でサービスを再開します。試験起動中はデータベースを移行しません。ランチャーの更新、互換番号の変更、スキーマ移行が必要な場合は、バックアップしてイメージを手動で切り替えてください。自動ロールバックの対象はプログラムのみです。

## デプロイメント

初期アカウントのユーザー名は `root`、パスワードは `123456` です。

### Docker Compose でソースからデプロイ

プロジェクトのルートで Jiewai API をビルドして起動します。

```shell
docker compose up -d --build
```

既定では、ホストのポート `3000` で Jiewai API にアクセスできます。ホスト側のポートを変更する場合は、ポートマッピングの最初の数値を変更してください。

Compose のサービス名は `jiewai-api` です。MySQL のデータは `./data/mysql`、アプリケーションのデータは `./data/jiewai-api`、ログは `./logs` に保存されます。MySQL の既定のユーザー名とデータベース名はいずれも `jiewai_api` です。SQLite の既定のファイル名は `jiewai-api.db` です。

既存の Compose 環境をアップグレードする場合は、旧アプリケーションコンテナを停止し、目的のバージョンに切り替えます。プロジェクトルートの `.env` で、`JIEWAI_DATA_DIR` にホスト上の既存のアプリケーションデータディレクトリを指定します。MySQL または PostgreSQL を使用する場合は、既存のデータベースの接続文字列を `SQL_DSN` に設定します。SQLite を使用する場合は `SQL_DSN=` と明記し、`SQLITE_PATH` に `/data/existing.db` など、コンテナ内から見た既存のデータベースファイルのパスを指定します。設定後、既存のボリュームを使って同じ Compose コマンドを実行します。

### 非公開の GHCR イメージ

イメージ公開後は、プル権限のあるアカウントを使用し、デプロイやアップグレード時にはバージョンタグを明示してください。コンテナを入れ替える際は、既存のデータボリュームまたはデータベースを再利用します。手順は中国語版 README の [GHCR イメージでのデプロイ](./README.md#使用发布镜像) を参照してください。

### Nginx と HTTPS

```nginx
server{
   server_name example.com;  # 実際のドメイン名に変更

   location / {
          client_max_body_size  64m;
          proxy_http_version 1.1;
          proxy_pass http://localhost:3000;  # それに応じてポートを変更
          proxy_set_header Host $host;
          proxy_set_header X-Forwarded-For $remote_addr;
          proxy_cache_bypass $http_upgrade;
          proxy_set_header Accept-Encoding gzip;
          proxy_read_timeout 300s;  # GPT-4 はより長いタイムアウトが必要
   }
}
```

Let's Encrypt と Certbot を使って HTTPS を設定します。

```bash
# Ubuntu に certbot をインストール:
sudo snap install --classic certbot
sudo ln -s /snap/bin/certbot /usr/bin/certbot
# 証明書の生成と Nginx 設定の変更
sudo certbot --nginx
# プロンプトに従う
# Nginx を再起動
sudo service nginx restart
```

一般的な Web サイトのデプロイ方法は、[デプロイガイド](https://iamazing.cn/page/how-to-deploy-a-website) を参照してください。

### 手動デプロイ

1. Node.js 24、pnpm 12.25.1、Go をインストールします。プロジェクトのルートで、フロントエンドを先にビルドし、続いて Go バイナリをビルドします。

   ```shell
   sh web/build.sh && go build -ldflags "-s -w" -o jiewai-api
   ```

2. バイナリを実行します。

   ```shell
   chmod u+x jiewai-api
   ./jiewai-api --port 3000 --log-dir ./logs
   ```

3. [http://localhost:3000/](http://localhost:3000/) からログインします。

### マルチマシンデプロイ
1. すべてのサーバに同じ `SESSION_SECRET` を設定する。
2. `SQL_DSN` を設定し、SQLite の代わりに MySQL を使用する。すべてのサーバは同じデータベースに接続する。
3. マスターノード以外のノードの `NODE_TYPE` を `slave` に設定する。
4. データベースから定期的に設定を同期するサーバーには `SYNC_FREQUENCY` を設定する。
5. マスター以外のノードでは、オプションで `FRONTEND_BASE_URL` を設定して、ページ要求をマスターサーバーにリダイレクトすることができます。
6. マスター以外のノードには Redis を個別にインストールし、`REDIS_CONN_STRING` を設定して、キャッシュの有効期限が切れていないときにデータベースにゼロレイテンシーでアクセスできるようにする。
7. メインサーバーでもデータベースへのアクセスが高レイテンシになる場合は、Redis を有効にし、`SYNC_FREQUENCY` を設定してデータベースから定期的に設定を同期する必要がある。

詳細は [環境変数](#環境変数) を参照してください。

## コンフィグ
システムは箱から出してすぐに使えます。

環境変数やコマンドラインパラメータを設定することで、システムを構成することができます。

システム起動後、`root` ユーザーとしてログインし、さらにシステムを設定します。

## 使用方法
`Channels` ページで API Key を追加し、`Tokens` ページでアクセストークンを追加する。

Jiewai API には [OpenAI API](https://platform.openai.com/docs/api-reference/introduction) と同じ形式でリクエストを送信できます。

クライアントの API Base に、デプロイした Jiewai API のアドレスを設定してください。API Key には Jiewai API で生成したトークンを使用します。API Base の形式はクライアントによって異なります。

```mermaid
graph LR
    A(ユーザ)
    A --->|リクエスト| B(Jiewai API)
    B -->|中継リクエスト| C(OpenAI)
    B -->|中継リクエスト| D(Azure)
    B -->|中継リクエスト| E(その他のダウンストリームチャンネル)
```

特定のチャンネルにリクエストを送るには、`Authorization: Bearer JIEWAI_API_KEY-CHANNEL_ID` のようにトークンの末尾にチャンネル ID を付けます。
チャンネル ID を指定するためには、トークンは管理者によって作成される必要があることに注意してください。

もしチャネル ID が指定されない場合、ロードバランシングによってリクエストが複数のチャネルに振り分けられます。

チャンネルプロキシのパスは `/v1/jiewai-api/proxy/:channelid/*target` です。レスポンスヘッダーの `X-Jiewai-Request-Id` で、ログ内のリクエストを特定できます。[API ドキュメント](./docs/API.md)

### 環境変数
1. `REDIS_CONN_STRING`: 設定すると、リクエストレート制限のためのストレージとして、メモリの代わりに Redis が使われる。
    + 例: `REDIS_CONN_STRING=redis://default:redispw@localhost:49153`
2. `SESSION_SECRET`: 設定すると、固定セッションキーが使用され、システムの再起動後もログインユーザーのクッキーが有効であることが保証されます。
    + 例: `SESSION_SECRET=random_string`
3. `SQL_DSN`: 設定すると、SQLite の代わりに指定したデータベースが使用されます。MySQL バージョン 8.0 を使用してください。
    + MySQL の設定例は `SQL_DSN=jiewai_api:jiewai_db_password@tcp(localhost:3306)/jiewai_api` です。
4. `LOG_SQL_DSN`: を設定すると、`logs`テーブルには独立したデータベースが使用されます。MySQLまたはPostgreSQLを使用してください。
5. `FRONTEND_BASE_URL`: 設定されると、バックエンドアドレスではなく、指定されたフロントエンドアドレスが使われる。
    + 例: `FRONTEND_BASE_URL=<frontend-url>`
6. `SYNC_FREQUENCY`: 設定された場合、システムは定期的にデータベースからコンフィグを秒単位で同期する。設定されていない場合、同期は行われません。
    + 例: `SYNC_FREQUENCY=60`
7. `NODE_TYPE`: 設定すると、ノードのタイプを指定する。有効な値は `master` と `slave` である。設定されていない場合、デフォルトは `master`。
    + 例: `NODE_TYPE=slave`
8. `CHANNEL_TEST_FREQUENCY`: 設定すると、チャンネルを定期的にテストする。設定されていない場合、テストは行われません。
    + 例: `CHANNEL_TEST_FREQUENCY=1440`
9. `POLLING_INTERVAL`: チャネル残高の更新とチャネルの可用性をテストするときのリクエスト間の時間間隔 (秒)。デフォルトは間隔なし。
    + 例: `POLLING_INTERVAL=5`

### コマンドラインパラメータ

1. `--port <port_number>`: サーバがリッスンするポート番号を指定。デフォルトは `3000` です。
    + 例: `--port 3000`
2. `--log-dir <log_dir>` はログディレクトリを指定します。既定値は `./logs` です。ログファイル名は既定で `jiewai-api-YYYYMMDD.log` です。`ONLY_ONE_LOG_FILE=true` の場合は `jiewai-api.log` を使用します。
    + 指定例は `--log-dir ./logs` です。
3. `--version` は Jiewai API のバージョンを表示して終了します。
4. `--help`: コマンドの使用法ヘルプとパラメータの説明を表示。

## FAQ

1. 利用料金はどのように計算されますか？
    + モデルとチャネルの種類ごとに設定した単価で計算します。トークン課金では入力と出力を別々の単価で計算し、合計にグループ倍率を適用します。リクエスト単位、画像単位、文字数単位の課金もあります。
2. アカウント残高は十分なのに、"insufficient quota" と表示されるのはなぜですか？
    + トークンのクォータが十分かどうかご確認ください。トークンクォータはアカウント残高とは別のものです。
    + トークンクォータは最大使用量を設定するためのもので、ユーザーが自由に設定できます。
3. チャンネルを使おうとすると "No available channels" と表示されます。どうすればいいですか？
    + ユーザーとチャンネルグループの設定を確認してください。
    + チャンネルモデルの設定も確認してください。
4. チャンネルテストがエラーを報告する: "invalid character '<' looking for beginning of value"
    + このエラーは、返された値が有効な JSON ではなく、HTML ページである場合に発生する。
    + ほとんどの場合、デプロイサイトのIPかプロキシのノードが CloudFlare によってブロックされています。
5. ChatGPT Next Web でエラーが発生しました: "Failed to fetch"
    + デプロイ時に `BASE_URL` を設定しないでください。
    + インターフェイスアドレスと API Key が正しいか再確認してください。
6. デプロイ後にページが真っ白になる場合はどうすればよいですか？
    + デプロイ先の `/api/status` が応答し、ブラウザーがフロントエンドのファイルを読み込めるか確認してください。バイナリを手動でビルドした場合は、フロントエンドを先にビルドしたことを確認してください。[手動デプロイ](#手動デプロイ)
7. 初回インストールではどのデータベースを使えばよいですか？
    + v1.0.0 の初回インストールでは空のデータベースを使用してください。ログ用に別のデータベースを指定する場合も同様です。SQLite の場合は `SQLITE_PATH` に新しいファイルのパスを指定してください。

## 関連プロジェクト

* [FastGPT](https://github.com/labring/FastGPT): LLM に基づく知識質問応答システム
* [CherryStudio](https://github.com/CherryHQ/cherry-studio):  マルチプラットフォーム対応のAIクライアント。複数のサービスプロバイダーを統合管理し、ローカル知識ベースをサポートします。

## 注

本プロジェクトはオープンソースプロジェクトです。OpenAI の[利用規約](https://openai.com/policies/terms-of-use)および**適用される法令**を遵守してご利用ください。違法な目的での利用はご遠慮ください。

Jiewai API は JustSong によるオリジナルのオープンソースプロジェクトをベースにしています。

Jiewai API やその派生プロジェクトを配布する際は、原著作権表示 `Copyright (c) 2023 JustSong` と MIT ライセンスの許諾文を保持してください。[LICENSE](./LICENSE)

MIT ライセンスによると、このプロジェクトを利用するリスクと責任は利用者が負うべきであり、このオープンソースプロジェクトの開発者は責任を負いません。

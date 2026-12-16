# nagi-bastion

AI 用の保管庫を、ホスト側でメモリの上だけで復号して持つ常駐プログラム。koya のコンテナの中の nagi-cli や、AI が操作するブラウザの nagi-extension の求めに応じて、値を返す。考え方は [docs/ai-access.md](../docs/ai-access.md)。

**返した値は AI から読める前提で使う。** AI 用の保管庫には、漏れても被害が小さい値だけを入れる。人の保管庫を nagi-bastion で開いてはいけない。

| OS | 常駐のしかた | 操作 |
|---|---|---|
| Linux | systemd のユーザーのサービス（`nagi-bastion run`） | 端末で `nagi-bastion login`・`unlock`・`lock`・`status` |
| Windows | タスクトレイ（`nagi-bastion-tray.exe`） | タスクトレイのメニュー。`nagi-bastion.exe login`・`unlock` なども使える |

Go で書いた実行ファイル 1 つで動く（Node.js などは要らない）。

## 1. 準備（初回だけ）

### 1.1 infra をデプロイする

nagi-bastion 用のアプリクライアント（`BastionClient`）を含む版の infra をデプロイする（[docs/operations.md](../docs/operations.md) 2 章）。画面の `config.json` に `bastionClientId` が入っていれば済んでいる。

### 1.2 AI 用の利用者と保管庫を作る

1. 人の利用者とは別のメールアドレスで、AI 用の利用者を作る（[docs/operations.md](../docs/operations.md) 3 章「追加」と同じ手順）。
2. ブラウザのプライベートウィンドウで nagi-vault の画面を開き、AI 用の利用者でログインして保管庫を作る。**マスターパスワードは人の保管庫と別にする。**
3. AI に使わせる値だけを入れる。

### 1.3 入れる

実行ファイルと rpm は、GitHub Actions（[.github/workflows/bastion.yml](../.github/workflows/bastion.yml)）で作る。

- `bastion-v<版>` のタグ（例 `bastion-v0.1.0`）を push すると、GitHub Releases の「nagi-bastion <版>」に添付される。そこから取る。
- main への push と pull request（`bastion/` を変えたとき）でも作り、Actions の成果物（`nagi-bastion`）に残す。

手元で作るときは `./build.sh`（Go 1.26 以上。cgo は使わないので、Linux から Windows 用も作れる。rpm は nfpm を `go run` で取ってきて作る）。

**Linux（RHEL・Fedora 系）は rpm で入れる（おすすめ）**

```bash
sudo dnf install ./dist/nagi-bastion-<版>-1.x86_64.rpm     # arm64 なら .aarch64.rpm
```

- `/usr/bin/nagi-bastion` と、ユーザーのサービスのユニット `/usr/lib/systemd/user/nagi-bastion.service` が入る。入れただけでは動かない（どのユーザーで動かすかを決めてから有効にする）。2 章の `install-service` は要らない。
- rpm の版は、タグ `bastion-v1.2.3` の `1.2.3`。タグ以外で作ったものは `0.0.0`（手元では `VERSION=v0.1.0 ./build.sh` で指定できる）。
- パッケージには署名をしていない。署名がないと断られたら、`dnf install --nogpgcheck` で入れる。
- 消すときは `sudo dnf remove nagi-bastion`。先に、動かしている各ユーザーで `systemctl --user disable --now nagi-bastion` を実行する。設定・トークン・記録は消さない。

**rpm を使わない場合・Windows**は、実行ファイルを置く。

| ファイル | 置き場所の例 |
|---|---|
| `nagi-bastion-linux-amd64`（arm64 なら `-arm64`） | Linux の `~/.local/bin/nagi-bastion` |
| `nagi-bastion-tray-windows-amd64.exe` | Windows の `%LocalAppData%\Programs\nagi-bastion\nagi-bastion-tray.exe` |
| `nagi-bastion-windows-amd64.exe` | Windows の同じ場所の `nagi-bastion.exe`（トークンの作成に使う） |

```bash
install -m 755 dist/nagi-bastion-linux-amd64 ~/.local/bin/nagi-bastion
```

### 1.4 設定ファイルを書く

置き場所は、Linux が `~/.config/nagi-bastion/config.json`、Windows が `%AppData%\nagi-bastion\config.json`。

```json
{
  "appUrl": "https://xxxx.cloudfront.net/",
  "user": "ai@example.com",
  "listen": "127.0.0.1:7660",
  "idleLockMinutes": 15
}
```

| 項目 | 内容 |
|---|---|
| `appUrl` | nagi-vault の画面の URL（`out AppUrl`） |
| `user` | AI 用の利用者のメールアドレス。違う利用者でログインしたら止まる |
| `listen` | 待ち受けるアドレスとポート。既定は `127.0.0.1:7660` |
| `idleLockMinutes` | この分数だけ使われなければ施錠する。既定は 15 |

**Linux の koya からつなぐ場合**：koya（rootless podman の pasta）からは、ホストの 127.0.0.1 だけで待ち受けるサービスに届かない。`listen` をホストの LAN 側のアドレス（例 `192.168.1.10:7660`）にする。接続用トークンを持つ相手は値を取り出せるので、トークンを koya 以外に置かない。必要ならファイアウォールで、LAN のほかの機器からの接続を止める。

Windows の koya（gvproxy）からは、`host.docker.internal` でホストの 127.0.0.1 に届くので、既定のままでよい。

### 1.5 接続用トークンを作る

使う側ごとに作る。表示は一度だけなので、使う側に設定する。

```bash
nagi-bastion token add cli
nagi-bastion token add extension
nagi-bastion token list
nagi-bastion token remove cli   # 動いている nagi-bastion は、起動し直すまで古い一覧を使う
```

ファイル（`tokens.json`、権限 600）にはハッシュだけを置く。

## 2. Linux：ユーザーのサービスとして常駐させる

rpm で入れた場合は、ユニットが入っているので、`install-service` を飛ばして `systemctl --user daemon-reload` から始める。

```bash
nagi-bastion install-service                 # rpm を使わないときだけ。~/.config/systemd/user/nagi-bastion.service を置く
systemctl --user daemon-reload
systemctl --user enable --now nagi-bastion
sudo loginctl enable-linger $USER            # ログアウトしても動かし続ける（一度だけ）
journalctl --user -u nagi-bastion -f         # ログを見る
```

ユニットは、置いた実行ファイルの場所を指す。ファイルを動かしたら、`install-service` をやり直す。雛形は [packaging/nagi-bastion.service](packaging/nagi-bastion.service)。
設定ファイルか接続用トークンが無いと、終了コード 2 で止まり、繰り返し起動しない。

### 2.1 ログインと解錠

サービスには端末が無いので、別の端末からコマンドで操作する。コマンドとサービスは、本人だけが使える操作用ソケット（`$XDG_RUNTIME_DIR/nagi-bastion/control.sock`、権限 600）でつながる。マスターパスワードはネットワークに出ない。

```bash
nagi-bastion login     # 表示された URL をブラウザで開き、AI 用の利用者でログインする
nagi-bastion unlock    # マスターパスワードを入力する（画面には出ない）
nagi-bastion status
nagi-bastion lock
```

- ログイン用の URL は、ブラウザの**プライベートウィンドウ**で開く（人のログイン状態が残っていると、人の利用者でログインしてしまうため）。
- ログインすると `http://localhost:7661/callback` に戻る。ブラウザが別のマシンにあって戻り先に届かないときは、ブラウザのアドレス欄の URL を `nagi-bastion login` の端末に貼り付けて Enter を押す。
- ログインの有効期限は 12 時間。切れた後の `unlock` は、前に取得した保管庫で解錠する（最新ではない可能性がある）。最新を取りたいときは `login` し直す。

## 3. Windows：タスクトレイに常駐させる

`nagi-bastion-tray.exe` を起動すると、タスクトレイに鍵穴のアイコン（施錠中は灰色、解錠中は橙色）が出る。

| メニュー | 内容 |
|---|---|
| ログイン… | 既定のブラウザでログイン画面を開く。AI 用の利用者でログインする |
| 解錠… | マスターパスワードの入力画面を出す。未ログインなら、ログインを促す |
| 施錠 | すぐに施錠する |
| 取り出しの記録を開く | `%LocalAppData%\nagi-bastion\audit.log` をメモ帳で開く |
| Windows の起動時に開始 | ログオン時に自動で起動する（`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`） |
| 終了 | 施錠して終了する |

値を取り出されたとき、ログイン・解錠・施錠したとき、不正なトークンの要求を拒否したときは、通知を出す。
人のログイン状態がブラウザに残っている場合は、開いたログイン画面の URL をプライベートウィンドウで開き直す。

## 4. 自動ロック

使われない時間が `idleLockMinutes` を超えると施錠する。施錠中の要求には 423 を返す。解錠し直すと、最新の保管庫を取得し直す。

## 5. API

すべての要求に `Authorization: Bearer <接続用トークン>` が要る。本文は受け付けない。

| メソッドとパス | 応答 |
|---|---|
| `GET /v1/status` | `{ locked, entries, idleLockMinutes, lockAt }` |
| `GET /v1/entries?q=<部分一致>&url=<URL>` | `{ entries: [{ id, title, group, userName, url, fieldNames, attachmentNames }] }`。値は含まない。`url` は、項目の URL のホストが同じか上位のドメインのものを返す |
| `GET /v1/entries/{id}` | `{ entry: { ...上と同じ, password, notes, fields } }`。`fields` は標準以外のフィールドの値 |
| `POST /v1/lock` | すぐに施錠する |

| 状態 | 意味 |
|---|---|
| 401 | トークンが無い・違う |
| 404 | 項目が無い |
| 413 | 本文付きの要求 |
| 423 | 施錠中。ホストで解錠する |

```bash
curl -s -H "Authorization: Bearer $NAGI_BASTION_TOKEN" "http://192.168.1.10:7660/v1/entries?q=github"
```

## 6. 取り出しの記録

Linux は `~/.local/state/nagi-bastion/audit.log`、Windows は `%LocalAppData%\nagi-bastion\audit.log`（JSON Lines、権限 600）。要求ごとの時刻・トークンの名前・接続元・パス・状態、値を返した項目の ID とタイトル、ログイン・取得・解錠・施錠を書く。**値は書かない。**

## 7. 保管庫の読み込みについて

KDBX 4 の読み込みは自前で実装している（`internal/kdbx`）。Go の代表的なライブラリ（gokeepasslib v3.7.1）が、nagi-vault の画面が使う Argon2id に対応していないため。対応するのは、鍵導出が Argon2id・Argon2d・AES-KDF、暗号が AES-256・ChaCha20。KDBX 3 には対応しない。
テスト用の保管庫（`internal/kdbx/testdata/*.kdbx`）は、画面と同じ kdbxweb で `testdata/gen.mjs` が作ったもの。

## 8. 開発

```bash
go test ./...                 # テスト
GOOS=windows go vet ./...     # Windows 用のコード（タスクトレイ）の確認
./build.sh                    # dist/ に実行ファイルと rpm を作る
```

依存パッケージは、公開から 14 日以上たった版に固定する（HANDOFF.md 3.4）。

### 8.1 リリース

```bash
git tag bastion-v0.1.0 && git push origin bastion-v0.1.0
```

GitHub Actions が、テスト・ビルドの後に Releases を作り、Linux（amd64・arm64）・Windows の実行ファイル、rpm（x86_64・aarch64）、`SHA256SUMS` を添付する。

## 9. 限界

- 返した値は、nagi-cli・nagi-extension を通して AI から読める（[docs/ai-access.md](../docs/ai-access.md) 2.2 節）。
- 施錠しても、Go ではメモリ上の値（文字列）を確実に消す手段が無い。参照を外して、ガベージコレクションに任せている。systemd のユニットではコアダンプを止めている。
- nagi-bastion は保管庫を書き換えない。値を変えるときは nagi-vault の画面で行い、施錠して解錠し直す。
- Windows のタスクトレイ版は、ビルドと静的な確認（`go vet`）だけで、Windows の実機ではまだ動かしていない。

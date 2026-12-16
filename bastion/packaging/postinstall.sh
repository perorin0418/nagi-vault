#!/bin/sh
# 入れた後: 次にすることを出す（自動では動かさない。どのユーザーで動かすかは入れた人が決める）
# ユニットはユーザーのサービス（/usr/lib/systemd/user）なので、root の systemctl daemon-reload は効かない。
# 各ユーザーの systemd に読ませるのは、案内の systemctl --user daemon-reload で行う。
# 更新（入れ直し）のときは案内を出さない（rpm は $1 が 2 以上）
case "$1" in
  [2-9]*) exit 0 ;;
esac
cat <<'MSG'
nagi-bastion を入れました。動かすユーザーで、次の手順で使い始めます:
  1. 設定ファイル ~/.config/nagi-bastion/config.json を書く
  2. 接続用トークンを作る:   nagi-bastion token add cli
  3. 常駐させる:             systemctl --user daemon-reload
                             systemctl --user enable --now nagi-bastion
                             sudo loginctl enable-linger <ユーザー名>   # ログアウトしても動かし続ける
  4. ログインと解錠:         nagi-bastion login && nagi-bastion unlock
詳しくは /usr/share/doc/nagi-bastion/README.md
MSG
exit 0

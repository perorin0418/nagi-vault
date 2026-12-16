#!/bin/sh
# 消す前: ユーザーのサービスは、各ユーザーの systemd が動かしているので、root からは止めない（設定・トークン・記録も消さない）
# 更新（新しい版への入れ直し）のときは何も出さない（rpm は $1 が 1 以上）
case "$1" in
  0) ;;
  *) exit 0 ;;
esac
cat <<'MSG'
nagi-bastion を消します。動いているサービスは、各ユーザーで止めてください:
  systemctl --user disable --now nagi-bastion
設定・接続用トークン（~/.config/nagi-bastion）と取り出しの記録（~/.local/state/nagi-bastion）は残ります。
MSG
exit 0

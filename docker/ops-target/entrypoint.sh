#!/bin/sh
# 假 RHEL 目标机入口（多站点运维演练）：
#   1) 预建部署账号 aiformly-admin（sudo 全量 NOPASSWD，模拟客户端已建好账号；
#      deploy:system 随后安装 /etc/sudoers.d/aiformly-deploy 白名单收紧）
#   2) authorized_keys（挂载的演练公钥）
#   3) 服务用户 aiformly + keys 目录 + 引导密码文件（首次引导零竞态，
#      与 task docker:provision-password 同语义）
#   4) 启动真实 sshd
set -eu

DEPLOY_USER=${DEPLOY_USER:-aiformly-admin}
SUDO_GROUP=${SUDO_GROUP:-wheel}
PUBKEY_FILE=${PUBKEY_FILE:-/opt/drill/deploy.pub}
BOOTSTRAP_FILE=${BOOTSTRAP_FILE:-/opt/drill/bootstrap.password}

# 1) 部署账号（sudo 组随发行版：RHEL 系 wheel / Debian 系 sudo，见 Dockerfile.debian）
if ! id -u "$DEPLOY_USER" >/dev/null 2>&1; then
    useradd -m -s /bin/bash -G "$SUDO_GROUP" "$DEPLOY_USER"
fi
printf '%s ALL=(root) NOPASSWD: ALL\n' "$DEPLOY_USER" > /etc/sudoers.d/00-drill-bootstrap
chmod 440 /etc/sudoers.d/00-drill-bootstrap

# 2) authorized_keys
install -d -m 700 -o "$DEPLOY_USER" -g "$DEPLOY_USER" "/home/$DEPLOY_USER/.ssh"
cat "$PUBKEY_FILE" > "/home/$DEPLOY_USER/.ssh/authorized_keys"
chown "$DEPLOY_USER:$DEPLOY_USER" "/home/$DEPLOY_USER/.ssh/authorized_keys"
chmod 600 "/home/$DEPLOY_USER/.ssh/authorized_keys"

# 3) 服务用户 + keys 目录 + 引导密码
getent group aiformly >/dev/null 2>&1 || groupadd -r aiformly
id -u aiformly >/dev/null 2>&1 || \
    useradd -r -g aiformly -s /sbin/nologin -d /var/lib/aiformly aiformly
install -d -m 750 -o aiformly -g aiformly /etc/aiformly/keys
install -m 600 -o aiformly -g aiformly "$BOOTSTRAP_FILE" /etc/aiformly/keys/bootstrap.password

# 4) sshd
ssh-keygen -A >/dev/null
/usr/sbin/sshd
exec tail -f /dev/null

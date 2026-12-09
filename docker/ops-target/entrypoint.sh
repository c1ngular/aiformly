#!/bin/sh
# 假 RHEL 目标机入口（多站点运维演练），两种模式：
#   常规模式（默认）：预建部署账号 aiformly-admin（sudo 全量 NOPASSWD，模拟
#     「客户端已建好部署账号」；deploy:system 随后安装 sudoers 白名单收紧）
#     + authorized_keys（挂载的演练公钥）
#   pristine 模式（DRILL_PRISTINE=1）：bootstrap 演练用——不预建部署账号、
#     authorized_keys 留空、root 密码可登录（/opt/drill/root.password），
#     部署账号/公钥/sudo 组由 site:init-server（scripts/site_bootstrap.sh）
#     经 root 密码会话现场完成；NOPASSWD sudoers 由演练补装（s5 收紧）
# 两种模式共用：服务用户 aiformly + keys 目录 + 引导密码文件 + 真实 sshd
set -eu

DEPLOY_USER=${DEPLOY_USER:-aiformly-admin}
SUDO_GROUP=${SUDO_GROUP:-wheel}
PUBKEY_FILE=${PUBKEY_FILE:-/opt/drill/deploy.pub}
BOOTSTRAP_FILE=${BOOTSTRAP_FILE:-/opt/drill/bootstrap.password}
DRILL_PRISTINE=${DRILL_PRISTINE:-0}

# 服务用户 + keys 目录 + 引导密码（两种模式都需要）
getent group aiformly >/dev/null 2>&1 || groupadd -r aiformly
id -u aiformly >/dev/null 2>&1 || \
    useradd -r -g aiformly -s /sbin/nologin -d /var/lib/aiformly aiformly
install -d -m 750 -o aiformly -g aiformly /etc/aiformly/keys
install -m 600 -o aiformly -g aiformly "$BOOTSTRAP_FILE" /etc/aiformly/keys/bootstrap.password

if [ "$DRILL_PRISTINE" = "1" ]; then
    # root 密码登录（bootstrap 会话唯一入口）。drop-in 用 zz- 前缀：sshd_config
    # 「首值生效」语义下，deploy:system 装上的 aiformly-hardening.conf（字母序在前）
    # 自动压制本文件的宽松值，加固后 root 密码登录被拒（s5 有实弹断言）
    printf 'root:%s\n' "$(cat /opt/drill/root.password)" | chpasswd
    printf 'PermitRootLogin yes\nPasswordAuthentication yes\n' \
        > /etc/ssh/sshd_config.d/zz-drill-pristine.conf
    chmod 600 /etc/ssh/sshd_config.d/zz-drill-pristine.conf
else
    # 1) 部署账号（sudo 组随发行版：RHEL 系 wheel / Debian 系 sudo）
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
fi

# 3) sshd
ssh-keygen -A >/dev/null
/usr/sbin/sshd
exec tail -f /dev/null

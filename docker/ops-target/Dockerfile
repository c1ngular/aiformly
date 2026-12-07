# docker/ops-target/Dockerfile —— 多站点运维演练的假 RHEL 目标机。
#
# deploy_ssh.sh 的远端脚本按 RHEL 语义编写（sudo/runuser/firewalld/systemd/sshd/
# openssl/tar/sha256sum）。真机演练需要 staging 主机（docs/multisite_ops_design.md
# §9 P3 遗留项），本镜像用容器等价替代：
#   - rockylinux:9 真包：sudo/openssh-server/runuser(util-linux)/openssl/tar/sqlite3
#   - 三个 shim：systemctl（真起真停应用进程，读已安装的 unit 文件驱动）/
#     firewall-cmd（rich rules 落盘）/ journalctl（读应用日志文件）
#   - 应用本体跑真 Release Bundle 二进制：health/备份/维护 API/登录全部实弹
#
# 演练约定（entrypoint.sh）：
#   /opt/drill/deploy.pub          部署公钥（drill 生成，挂载进容器）
#   /opt/drill/bootstrap.password  首次引导管理员密码文件（挂载进容器）
#   部署账号 sudo 全量 NOPASSWD 预置（模拟「客户端已建好部署账号」），
#   deploy:system 随后安装 /etc/sudoers.d/aiformly-deploy 白名单收紧到部署命令。
FROM rockylinux:9

RUN dnf -y install openssh-server sudo openssl tar gzip findutils util-linux \
        shadow-utils sqlite libcap procps-ng \
    && dnf clean all \
    && mkdir -p /run/systemd/system /var/lib/aiformly-firewalld /var/log/aiformly

COPY shims/ /usr/local/aiformly-shims/
# sudoers 白名单固定引用 /usr/bin/{systemctl,firewall-cmd,journalctl}，
# shim 必须落在这些路径上（符号链接即可）。
RUN chmod 755 /usr/local/aiformly-shims/* \
    && ln -sf /usr/local/aiformly-shims/systemctl /usr/bin/systemctl \
    && ln -sf /usr/local/aiformly-shims/firewall-cmd /usr/bin/firewall-cmd \
    && ln -sf /usr/local/aiformly-shims/journalctl /usr/bin/journalctl

COPY entrypoint.sh /entrypoint.sh
RUN chmod 755 /entrypoint.sh

EXPOSE 22 80 443
ENTRYPOINT ["/entrypoint.sh"]

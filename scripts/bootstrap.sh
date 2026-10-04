#!/usr/bin/env bash
# Provisions a CentOS Stream 10 droplet for FieldMedic. Idempotent.
#   fresh droplet: ssh root@HOST 'bash -s' < scripts/bootstrap.sh
#   re-run:        ssh lus20@HOST 'sudo bash -s' < scripts/bootstrap.sh
set -euo pipefail

repo=git@github.com:shengyuan-lu/FieldMedic.git
developers=(
  "lus20:ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIF2bAHFDagUedmy0dAQVBzwY1jiy40CV/yu/fM2U5wXi shengyuan@MacBook_Pro_16"
  "angelaqc:ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHXefFFvk0MJafF4SNRF0o1uXNcpxvedg/kZ96f3yByG angelaqc@stanford.edu"
)
deploy_key="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIP8aVMsj9wTdm1mCUT5b2maYUexIp0evF6vLiN4QEarP gha-deploy-fieldmedic"

if ! command -v docker &>/dev/null; then
  dnf install -y dnf-plugins-core
  dnf config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo
  dnf install -y docker-ce docker-ce-cli containerd.io
fi
dnf install -y git dnf-automatic
systemctl enable --now docker

# 2 GB of swap: without it, one memory spike (a build, a leak) starves sshd and the
# droplet stops answering. Low swappiness keeps it for emergencies.
if [[ ! -f /swapfile ]]; then
  fallocate -l 2G /swapfile
  chmod 600 /swapfile
  mkswap -q /swapfile
fi
swapon --show=NAME --noheadings | grep -qx /swapfile || swapon /swapfile
grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap defaults 0 0' >> /etc/fstab
echo 'vm.swappiness = 10' > /etc/sysctl.d/90-fieldmedic-swap.conf
sysctl -q -p /etc/sysctl.d/90-fieldmedic-swap.conf

# Daily automatic security updates.
sed -i 's/^upgrade_type = .*/upgrade_type = security/; s/^apply_updates = .*/apply_updates = yes/' /etc/dnf/automatic.conf
systemctl enable --now dnf-automatic.timer

add_key() { # user key
  local dir=/home/$1/.ssh
  install -d -m 700 -o "$1" -g "$1" "$dir"
  touch "$dir/authorized_keys"
  grep -qxF "$2" "$dir/authorized_keys" || echo "$2" >> "$dir/authorized_keys"
  chown "$1:$1" "$dir/authorized_keys" && chmod 600 "$dir/authorized_keys"
}

# Developers: passwordless sudo and docker.
groupadd -f developers
echo '%developers ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/developers
chmod 440 /etc/sudoers.d/developers
visudo -cq
rm -f /etc/sudoers.d/wheel-nopasswd
for entry in "${developers[@]}"; do
  user=${entry%%:*}
  id "$user" &>/dev/null || useradd -m "$user"
  usermod -aG developers,docker "$user"
  gpasswd -d "$user" wheel &>/dev/null || true
  add_key "$user" "${entry#*:}"
  sudo -u "$user" touch "/home/$user/.hushlogin"
done

# Service account the deploy workflow logs in as.
id fieldmedic &>/dev/null || useradd -m fieldmedic
usermod -aG docker fieldmedic
add_key fieldmedic "$deploy_key"
ssh_dir=/home/fieldmedic/.ssh
[[ -f $ssh_dir/github_deploy ]] || ssh-keygen -q -t ed25519 -N "" -C "fieldmedic@$(hostname)" -f $ssh_dir/github_deploy
printf 'Host github.com\n  IdentityFile ~/.ssh/github_deploy\n  IdentitiesOnly yes\n' > $ssh_dir/config
grep -qs '^github.com ' $ssh_dir/known_hosts || ssh-keyscan -t ed25519 github.com >> $ssh_dir/known_hosts 2>/dev/null
chown -R fieldmedic:fieldmedic $ssh_dir
chmod 600 $ssh_dir/config $ssh_dir/known_hosts
restorecon -R /home

# Sandbox (the only directory the agent may modify) and history database; containers run as uid 65532.
install -d -m 755 -o 65532 -g 65532 /var/lib/fieldmedic/sandbox /var/log/fieldmedic
cat > /etc/logrotate.d/fieldmedic <<'ROTATE'
/var/log/fieldmedic/*.jsonl {
  daily
  rotate 30
  compress
  missingok
  copytruncate
}
ROTATE

# Host CLI: `fieldmedic status` runs the CLI inside the agent container.
printf '#!/bin/sh\nexec docker exec fieldmedic /fieldmedic "$@"\n' > /usr/local/bin/fieldmedic
chmod 755 /usr/local/bin/fieldmedic

systemctl disable --now cockpit.socket 2>/dev/null || true

if sudo -iu fieldmedic git ls-remote "$repo" &>/dev/null; then
  [[ -d /home/fieldmedic/fieldmedic ]] || sudo -iu fieldmedic git clone -q "$repo" fieldmedic
  echo "bootstrap done; run the Deploy workflow"
else
  echo "Add this as a read-only deploy key on GitHub, then re-run:"
  cat $ssh_dir/github_deploy.pub
fi

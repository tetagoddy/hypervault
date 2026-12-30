#!/usr/bin/env bash
set -euo pipefail

PUID="${PUID:-1026}"
PGID="${PGID:-100}"
RUN_DIR="${RUN_DIR:-/run/hypervault}"
DATA_DIR="${DATA_DIR:-/data}"
BACKUP_DIR="${BACKUP_DIR:-/backups}"

# Ensure group & user matching PUID/PGID exist for gosu + smbd mapping.
if ! getent group "${PGID}" >/dev/null 2>&1; then
  groupadd -g "${PGID}" hypervault || true
fi
GROUP_NAME="$(getent group "${PGID}" | cut -d: -f1)"
GROUP_NAME="${GROUP_NAME:-hypervault}"

if ! getent passwd "${PUID}" >/dev/null 2>&1; then
  useradd -M -s /usr/sbin/nologin -u "${PUID}" -g "${PGID}" hypervault || true
fi
USER_NAME="$(getent passwd "${PUID}" | cut -d: -f1)"
USER_NAME="${USER_NAME:-hypervault}"

# Always keep smbd lock/msg.sock/private strictly on container-internal /run FS
# to stay completely immune to Synology inherited Windows ACLs.
mkdir -p "${RUN_DIR}/samba"
chown "${PUID}:${PGID}" "${RUN_DIR}" "${RUN_DIR}/samba"
chmod 0700 "${RUN_DIR}" "${RUN_DIR}/samba"

# Ensure top-level mount dirs exist without recursively chmod-ing user backup files.
mkdir -p "${DATA_DIR}" "${BACKUP_DIR}"
if ! gosu "${PUID}:${PGID}" test -w "${DATA_DIR}" 2>/dev/null; then
  chown "${PUID}:${PGID}" "${DATA_DIR}" 2>/dev/null || echo "[hypervault] WARN: ${DATA_DIR} is not writable by ${PUID}:${PGID}" >&2
fi
if ! gosu "${PUID}:${PGID}" test -w "${BACKUP_DIR}" 2>/dev/null; then
  if [ -z "$(ls -A "${BACKUP_DIR}" 2>/dev/null)" ]; then
    chown "${PUID}:${PGID}" "${BACKUP_DIR}" 2>/dev/null || echo "[hypervault] WARN: ${BACKUP_DIR} is not writable by ${PUID}:${PGID}; please check host folder permissions." >&2
  else
    echo "[hypervault] WARN: ${BACKUP_DIR} is not writable by ${PUID}:${PGID}; please check host folder permissions." >&2
  fi
fi

echo "[hypervault] Starting as ${USER_NAME} (${PUID}:${PGID}) | WEB_PORT=${WEB_PORT:-8868} | RUN_DIR=${RUN_DIR}"
exec gosu "${PUID}:${PGID}" /usr/local/bin/hypervault "$@"

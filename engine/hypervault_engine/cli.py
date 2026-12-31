"""CLI entrypoint for the HyperVault Python protocol engine."""

from __future__ import annotations

import argparse
import sys

from .ipc import EngineController


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="HyperVault clean-room protocol engine")
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--data-dir", required=True)
    parser.add_argument("--backup-root", required=True)
    parser.add_argument("--kcp-port", type=int, default=49521)
    parser.add_argument("--host-ip", default="")
    parser.add_argument("--display-name", default="HyperVault NAS")
    parser.add_argument("--smb-user", default="hypervault")
    parser.add_argument("--smb-password", default="")
    parser.add_argument("--smb-port", type=int, default=1446)
    parser.add_argument("--paused", action="store_true")
    parser.add_argument("--directed-target", action="append", default=[])
    parser.add_argument("--extra-share", action="append", default=[])
    parser.add_argument("--peer-idle-timeout", type=int, default=3600)
    parser.add_argument("--unauth-idle-timeout", type=int, default=15)
    parser.add_argument("--sync-remove-dir", action="store_true")
    ns = parser.parse_args(argv)

    ctrl = EngineController(
        {
            "account_id": ns.account_id,
            "data_dir": ns.data_dir,
            "backup_root": ns.backup_root,
            "kcp_port": ns.kcp_port,
            "host_ip": ns.host_ip,
            "display_name": ns.display_name,
            "smb_user": ns.smb_user,
            "smb_password": ns.smb_password,
            "smb_port": ns.smb_port,
            "paused": ns.paused,
            "directed_targets": ns.directed_target,
            "extra_shares": ns.extra_share,
            "peer_idle_timeout": ns.peer_idle_timeout,
            "unauth_idle_timeout": ns.unauth_idle_timeout,
            "async_remove_dir": not ns.sync_remove_dir,
        }
    )
    ctrl.run_stdio()
    return 0


if __name__ == "__main__":
    sys.exit(main())

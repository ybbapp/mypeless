#!/usr/bin/env python3
"""Self-contained offline device update queue for macOS management hosts.

Runs directly with macOS /usr/bin/python3 (Python 3.9+ standard library only).
Supports staging release or dev artifacts (.ipa, .apk, macOS .zip), gating
updates to non-holiday Singapore time windows, and incrementally updating
allowlisted iOS/Android devices (plus optional macOS self-update).
"""

from __future__ import annotations

import argparse
import dataclasses
import datetime
import errno
import fcntl
import fnmatch
import hashlib
import json
import os
import pathlib
import plistlib
import re
import shutil
import subprocess
import sys
import tempfile
import typing
import zipfile
import zoneinfo

SCHEMA_VERSION = 1

DEFAULT_STATE_DIR = "~/Library/Application Support/MypelessUpdater"
DEFAULT_CONFIG_PATH = "~/.config/mypeless/offline-updater.env"
FALLBACK_CONFIG_PATH = "~/.config/mypeless/deploy-devices.env"
DEFAULT_HOLIDAYS_FILE = "~/.config/mypeless/sg-holidays.txt"
DEFAULT_LOG_DIR = "~/Library/Logs/MypelessUpdater"

LAUNCH_AGENT_LABEL = "com.ybbapp.mypeless.offline-updater"
DEFAULT_PLIST_PATH = f"~/Library/LaunchAgents/{LAUNCH_AGENT_LABEL}.plist"
LAUNCHD_PATH = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

LOG_MAX_BYTES = 2 * 1024 * 1024
COPY_CHUNK_SIZE = 64 * 1024

# MOM Singapore official gazetted Public Holidays (including observed Mondays-in-lieu).
BUILTIN_SG_HOLIDAYS: typing.FrozenSet[str] = frozenset(
    {
        # 2026
        "2026-01-01",
        "2026-02-17",
        "2026-02-18",
        "2026-03-21",
        "2026-04-03",
        "2026-05-01",
        "2026-05-27",
        "2026-05-31",
        "2026-06-01",
        "2026-08-09",
        "2026-08-10",
        "2026-11-08",
        "2026-11-09",
        "2026-12-25",
        # 2027
        "2027-01-01",
        "2027-02-06",
        "2027-02-07",
        "2027-02-08",
        "2027-03-10",
        "2027-03-26",
        "2027-05-01",
        "2027-05-17",
        "2027-05-20",
        "2027-08-09",
        "2027-10-28",
        "2027-12-25",
        # 2028
        "2028-01-01",
        "2028-01-26",
        "2028-01-27",
        "2028-02-27",
        "2028-02-28",
        "2028-04-14",
        "2028-05-01",
        "2028-05-05",
        "2028-05-09",
        "2028-08-09",
        "2028-10-17",
        "2028-12-25",
    }
)

PLATFORMS = ("ios", "android", "macos")
CHANNELS = ("release", "dev")
DEFAULT_EXTENSIONS = {"ios": ".ipa", "android": ".apk", "macos": ".zip"}
DATE_LINE_RE = re.compile(r"^(!?)(\d{4}-\d{2}-\d{2})$")


@dataclasses.dataclass
class Config:
    ios_devices: typing.List[str] = dataclasses.field(default_factory=list)
    android_devices: typing.List[str] = dataclasses.field(default_factory=list)
    deploy_denylist: typing.List[str] = dataclasses.field(default_factory=list)
    enable_macos_self_update: bool = False
    timezone: str = "Asia/Singapore"
    window_start_hour: int = 20
    window_end_hour: int = 10
    skip_weekends: bool = False
    holidays_file: str = DEFAULT_HOLIDAYS_FILE
    launch_ios_after_install: bool = False
    launch_android_after_install: bool = False
    launch_macos_after_install: bool = True
    device_probe_timeout_sec: int = 12
    ios_install_timeout_sec: int = 180
    android_install_timeout_sec: int = 120
    keep_old_packages: int = 1
    log_dir: str = DEFAULT_LOG_DIR
    config_path: typing.Optional[str] = None


@dataclasses.dataclass
class CmdResult:
    returncode: int
    stdout: str = ""
    stderr: str = ""
    timed_out: bool = False


CommandRunner = typing.Callable[[typing.Sequence[str], int], CmdResult]


def default_run_cmd(cmd: typing.Sequence[str], timeout: int) -> CmdResult:
    try:
        proc = subprocess.run(
            list(cmd),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            timeout=timeout,
            check=False,
        )
        return CmdResult(
            returncode=proc.returncode,
            stdout=proc.stdout or "",
            stderr=proc.stderr or "",
            timed_out=False,
        )
    except subprocess.TimeoutExpired as exc:
        out = exc.stdout.decode("utf-8", errors="replace") if isinstance(exc.stdout, bytes) else (exc.stdout or "")
        err = exc.stderr.decode("utf-8", errors="replace") if isinstance(exc.stderr, bytes) else (exc.stderr or "")
        return CmdResult(
            returncode=124,
            stdout=out,
            stderr=err or f"command timed out after {timeout}s",
            timed_out=True,
        )
    except FileNotFoundError as exc:
        return CmdResult(returncode=127, stdout="", stderr=str(exc), timed_out=False)


def utc_now() -> datetime.datetime:
    return datetime.datetime.now(datetime.timezone.utc)


def format_iso_utc(dt: datetime.datetime) -> str:
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=datetime.timezone.utc)
    else:
        dt = dt.astimezone(datetime.timezone.utc)
    return dt.replace(microsecond=0).isoformat().replace("+00:00", "Z")


def parse_iso_datetime(value: str) -> datetime.datetime:
    text = value.strip()
    if text.endswith("Z") or text.endswith("z"):
        text = text[:-1] + "+00:00"
    dt = datetime.datetime.fromisoformat(text)
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=datetime.timezone.utc)
    return dt


def expand_path(path_str: str) -> pathlib.Path:
    return pathlib.Path(os.path.expanduser(path_str))


def trim_error(text: str, max_len: int = 300) -> str:
    cleaned = " ".join((text or "").strip().split())
    if len(cleaned) <= max_len:
        return cleaned
    return cleaned[: max_len - 3] + "..."


class UpdaterLogger:
    def __init__(self, log_dir: typing.Union[str, pathlib.Path]) -> None:
        self.log_dir = expand_path(str(log_dir))
        self.log_path = self.log_dir / "updater.log"

    def _rotate_if_needed(self) -> None:
        try:
            if self.log_path.exists() and self.log_path.stat().st_size > LOG_MAX_BYTES:
                rotated = self.log_path.with_name(self.log_path.name + ".1")
                os.replace(str(self.log_path), str(rotated))
        except OSError:
            pass

    def log(self, level: str, event: str, **fields: typing.Any) -> None:
        ts = format_iso_utc(utc_now())
        parts = [f"{ts} [{level.upper()}] event={event}"]
        for key, val in fields.items():
            if val is None:
                continue
            rendered = json.dumps(val, ensure_ascii=False) if isinstance(val, (dict, list, bool)) else str(val)
            if any(ch.isspace() for ch in rendered) and not (
                rendered.startswith('"') or rendered.startswith("{") or rendered.startswith("[")
            ):
                rendered = json.dumps(rendered, ensure_ascii=False)
            parts.append(f"{key}={rendered}")
        line = " ".join(parts) + "\n"
        try:
            self.log_dir.mkdir(parents=True, exist_ok=True)
            self._rotate_if_needed()
            with open(self.log_path, "a", encoding="utf-8") as fh:
                fh.write(line)
        except OSError:
            pass

    def info(self, event: str, **fields: typing.Any) -> None:
        self.log("INFO", event, **fields)

    def warn(self, event: str, **fields: typing.Any) -> None:
        self.log("WARN", event, **fields)

    def error(self, event: str, **fields: typing.Any) -> None:
        self.log("ERROR", event, **fields)


def parse_csv(value: str) -> typing.List[str]:
    if not value:
        return []
    return [item.strip() for item in value.split(",") if item.strip()]


def parse_bool(value: str, default: bool = False) -> bool:
    norm = (value or "").strip().lower()
    if norm in ("1", "true", "yes", "on"):
        return True
    if norm in ("0", "false", "no", "off", ""):
        return False
    return default


def parse_int(value: str, default: int, min_val: typing.Optional[int] = None, max_val: typing.Optional[int] = None) -> int:
    try:
        parsed = int((value or "").strip())
    except ValueError:
        return default
    if min_val is not None and parsed < min_val:
        return default
    if max_val is not None and parsed > max_val:
        return default
    return parsed


def parse_env_text(text: str) -> typing.Dict[str, str]:
    result: typing.Dict[str, str] = {}
    for raw_line in text.splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export ") :].lstrip()
        if "=" not in line:
            continue
        key, raw_val = line.split("=", 1)
        key = key.strip()
        if not key:
            continue
        val = raw_val.strip()
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
            val = val[1:-1]
        else:
            # Strip unquoted inline comment preceded by whitespace.
            comment_match = re.search(r"\s+#", val)
            if comment_match:
                val = val[: comment_match.start()].rstrip()
        result[key] = val
    return result


def resolve_config_path(explicit_path: typing.Optional[str]) -> typing.Optional[pathlib.Path]:
    if explicit_path:
        return expand_path(explicit_path)
    env_path = os.environ.get("UPDATER_CONFIG", "").strip()
    if env_path:
        return expand_path(env_path)
    primary = expand_path(DEFAULT_CONFIG_PATH)
    if primary.exists():
        return primary
    fallback = expand_path(FALLBACK_CONFIG_PATH)
    if fallback.exists():
        return fallback
    return primary


def load_config(explicit_path: typing.Optional[str] = None) -> Config:
    cfg = Config()
    cfg_path = resolve_config_path(explicit_path)
    if cfg_path is None or not cfg_path.exists():
        cfg.config_path = str(cfg_path) if cfg_path else None
        return cfg

    cfg.config_path = str(cfg_path)
    raw = parse_env_text(cfg_path.read_text(encoding="utf-8"))

    if "IOS_DEVICES" in raw:
        cfg.ios_devices = parse_csv(raw["IOS_DEVICES"])
    if "ANDROID_DEVICES" in raw:
        cfg.android_devices = parse_csv(raw["ANDROID_DEVICES"])
    if "DEPLOY_DENYLIST" in raw:
        cfg.deploy_denylist = parse_csv(raw["DEPLOY_DENYLIST"])
    if "ENABLE_MACOS_SELF_UPDATE" in raw:
        cfg.enable_macos_self_update = parse_bool(raw["ENABLE_MACOS_SELF_UPDATE"], cfg.enable_macos_self_update)
    if "TIMEZONE" in raw and raw["TIMEZONE"].strip():
        cfg.timezone = raw["TIMEZONE"].strip()
    if "WINDOW_START_HOUR" in raw:
        cfg.window_start_hour = parse_int(raw["WINDOW_START_HOUR"], cfg.window_start_hour, 0, 23)
    if "WINDOW_END_HOUR" in raw:
        cfg.window_end_hour = parse_int(raw["WINDOW_END_HOUR"], cfg.window_end_hour, 0, 23)
    if "SKIP_WEEKENDS" in raw:
        cfg.skip_weekends = parse_bool(raw["SKIP_WEEKENDS"], cfg.skip_weekends)
    if "HOLIDAYS_FILE" in raw:
        cfg.holidays_file = raw["HOLIDAYS_FILE"].strip()
    if "LAUNCH_IOS_AFTER_INSTALL" in raw:
        cfg.launch_ios_after_install = parse_bool(raw["LAUNCH_IOS_AFTER_INSTALL"], cfg.launch_ios_after_install)
    if "LAUNCH_ANDROID_AFTER_INSTALL" in raw:
        cfg.launch_android_after_install = parse_bool(
            raw["LAUNCH_ANDROID_AFTER_INSTALL"], cfg.launch_android_after_install
        )
    if "LAUNCH_MACOS_AFTER_INSTALL" in raw:
        cfg.launch_macos_after_install = parse_bool(raw["LAUNCH_MACOS_AFTER_INSTALL"], cfg.launch_macos_after_install)
    if "DEVICE_PROBE_TIMEOUT_SEC" in raw:
        cfg.device_probe_timeout_sec = parse_int(raw["DEVICE_PROBE_TIMEOUT_SEC"], cfg.device_probe_timeout_sec, 1)
    if "IOS_INSTALL_TIMEOUT_SEC" in raw:
        cfg.ios_install_timeout_sec = parse_int(raw["IOS_INSTALL_TIMEOUT_SEC"], cfg.ios_install_timeout_sec, 5)
    if "ANDROID_INSTALL_TIMEOUT_SEC" in raw:
        cfg.android_install_timeout_sec = parse_int(
            raw["ANDROID_INSTALL_TIMEOUT_SEC"], cfg.android_install_timeout_sec, 5
        )
    if "KEEP_OLD_PACKAGES" in raw:
        cfg.keep_old_packages = parse_int(raw["KEEP_OLD_PACKAGES"], cfg.keep_old_packages, 0)
    if "LOG_DIR" in raw and raw["LOG_DIR"].strip():
        cfg.log_dir = raw["LOG_DIR"].strip()
    return cfg


def load_holidays(
    holidays_file: typing.Optional[str], logger: typing.Optional[UpdaterLogger] = None
) -> typing.Set[str]:
    holidays: typing.Set[str] = set(BUILTIN_SG_HOLIDAYS)
    if not holidays_file:
        return holidays
    path = expand_path(holidays_file)
    if not path.exists():
        return holidays
    try:
        lines = path.read_text(encoding="utf-8").splitlines()
    except OSError as exc:
        if logger:
            logger.warn("holidays_read_failed", path=str(path), error=str(exc))
        return holidays

    for lineno, raw_line in enumerate(lines, start=1):
        line = raw_line.split("#", 1)[0].strip()
        if not line:
            continue
        match = DATE_LINE_RE.match(line)
        if not match:
            if logger:
                logger.warn("holidays_malformed_line", path=str(path), line=lineno, value=line)
            continue
        negate, date_str = match.group(1), match.group(2)
        try:
            datetime.date.fromisoformat(date_str)
        except ValueError:
            if logger:
                logger.warn("holidays_invalid_date", path=str(path), line=lineno, value=line)
            continue
        if negate:
            holidays.discard(date_str)
        else:
            holidays.add(date_str)
    return holidays


def evaluate_schedule(
    now_dt: datetime.datetime,
    cfg: Config,
    holidays: typing.AbstractSet[str],
) -> typing.Tuple[bool, str, typing.Dict[str, typing.Any]]:
    if now_dt.tzinfo is None:
        now_dt = now_dt.replace(tzinfo=datetime.timezone.utc)
    tz = zoneinfo.ZoneInfo(cfg.timezone)
    local_dt = now_dt.astimezone(tz)
    local_date = local_dt.date().isoformat()
    hour = local_dt.hour
    weekday = local_dt.weekday()

    details: typing.Dict[str, typing.Any] = {
        "local_time": local_dt.replace(microsecond=0).isoformat(),
        "local_date": local_date,
        "timezone": cfg.timezone,
        "weekday": local_dt.strftime("%A"),
        "hour": hour,
        "window_start_hour": cfg.window_start_hour,
        "window_end_hour": cfg.window_end_hour,
        "skip_weekends": cfg.skip_weekends,
    }

    if local_date in holidays:
        return (False, "public_holiday", details)

    if cfg.skip_weekends and weekday >= 5:
        return (False, "weekend", details)

    start = cfg.window_start_hour
    end = cfg.window_end_hour
    if start == end:
        in_window = True
    elif start > end:
        in_window = hour >= start or hour < end
    else:
        in_window = start <= hour < end

    if not in_window:
        return (False, "outside_window", details)

    return (True, "allowed", details)


def compute_sha256(path: pathlib.Path) -> typing.Tuple[str, int]:
    digest = hashlib.sha256()
    total = 0
    with open(path, "rb") as fh:
        while True:
            chunk = fh.read(COPY_CHUNK_SIZE)
            if not chunk:
                break
            digest.update(chunk)
            total += len(chunk)
    return digest.hexdigest(), total


def atomic_write_bytes(path: pathlib.Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = path.parent / f".{path.name}.tmp.{os.getpid()}"
    try:
        with open(tmp_path, "wb") as fh:
            fh.write(data)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(str(tmp_path), str(path))
    except Exception:
        try:
            tmp_path.unlink()
        except OSError:
            pass
        raise


def atomic_write_json(path: pathlib.Path, payload: typing.Any) -> None:
    encoded = (json.dumps(payload, indent=2, sort_keys=True, ensure_ascii=False) + "\n").encode("utf-8")
    atomic_write_bytes(path, encoded)


def atomic_copy_or_move(src: pathlib.Path, dst: pathlib.Path, move: bool = False) -> None:
    dst.parent.mkdir(parents=True, exist_ok=True)
    if src.resolve() == dst.resolve():
        return
    tmp_path = dst.parent / f".{dst.name}.tmp.{os.getpid()}"
    try:
        if move:
            try:
                with open(src, "rb") as fh:
                    try:
                        os.fsync(fh.fileno())
                    except OSError:
                        pass
                os.replace(str(src), str(dst))
                return
            except OSError as exc:
                if exc.errno != errno.EXDEV:
                    raise
        with open(src, "rb") as src_fh, open(tmp_path, "wb") as dst_fh:
            while True:
                chunk = src_fh.read(COPY_CHUNK_SIZE)
                if not chunk:
                    break
                dst_fh.write(chunk)
            dst_fh.flush()
            os.fsync(dst_fh.fileno())
        os.replace(str(tmp_path), str(dst))
        if move:
            try:
                src.unlink()
            except OSError:
                pass
    except Exception:
        try:
            tmp_path.unlink()
        except OSError:
            pass
        raise


def acquire_queue_lock(state_dir: pathlib.Path) -> typing.Optional[typing.TextIO]:
    state_dir.mkdir(parents=True, exist_ok=True)
    lock_path = state_dir / "queue.lock"
    fh = open(lock_path, "a+", encoding="utf-8")
    try:
        fcntl.flock(fh.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError as exc:
        fh.close()
        if exc.errno in (errno.EAGAIN, errno.EACCES):
            return None
        raise
    try:
        fh.seek(0)
        fh.truncate()
        fh.write(f"pid={os.getpid()} started_at={format_iso_utc(utc_now())}\n")
        fh.flush()
    except OSError:
        pass
    return fh


def release_queue_lock(fh: typing.Optional[typing.TextIO]) -> None:
    if fh is None:
        return
    try:
        fcntl.flock(fh.fileno(), fcntl.LOCK_UN)
    except OSError:
        pass
    try:
        fh.close()
    except OSError:
        pass


def load_state(state_dir: pathlib.Path) -> typing.Dict[str, typing.Any]:
    path = state_dir / "state.json"
    default: typing.Dict[str, typing.Any] = {
        "schema": SCHEMA_VERSION,
        "devices": {"ios": {}, "android": {}, "macos": {}},
    }
    if not path.exists():
        return default
    try:
        loaded = json.loads(path.read_text(encoding="utf-8"))
        if not isinstance(loaded, dict):
            return default
        devices = loaded.get("devices")
        if not isinstance(devices, dict):
            devices = {}
        for plat in PLATFORMS:
            if not isinstance(devices.get(plat), dict):
                devices[plat] = {}
        loaded["schema"] = SCHEMA_VERSION
        loaded["devices"] = devices
        return loaded
    except (OSError, ValueError):
        return default


def save_state(state_dir: pathlib.Path, state: typing.Dict[str, typing.Any]) -> None:
    state["schema"] = SCHEMA_VERSION
    atomic_write_json(state_dir / "state.json", state)


def current_manifest_path(state_dir: pathlib.Path, platform: str) -> pathlib.Path:
    return state_dir / f"current-{platform}.json"


def load_current_manifest(state_dir: pathlib.Path, platform: str) -> typing.Optional[typing.Dict[str, typing.Any]]:
    path = current_manifest_path(state_dir, platform)
    if not path.exists():
        return None
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else None
    except (OSError, ValueError):
        return None


def sanitize_filename_part(value: typing.Optional[str], fallback: str = "unknown") -> str:
    cleaned = re.sub(r"[^A-Za-z0-9._-]+", "_", (value or "").strip()).strip("._-")
    return cleaned or fallback


def inspect_ipa(ipa_path: pathlib.Path) -> typing.Dict[str, typing.Any]:
    """Pure-Python inspection of an .ipa's Info.plist and embedded.mobileprovision."""
    meta: typing.Dict[str, typing.Any] = {
        "bundle_id": None,
        "version": None,
        "build": None,
        "profile_expiration": None,
        "provisioned_devices": None,
        "team_id": None,
    }
    info_re = re.compile(r"^Payload/([^/]+\.app)/Info\.plist$")
    with zipfile.ZipFile(ipa_path, "r") as zf:
        names = zf.namelist()
        app_prefix: typing.Optional[str] = None
        info_entry: typing.Optional[str] = None
        for name in names:
            match = info_re.match(name)
            if match:
                app_prefix = f"Payload/{match.group(1)}/"
                info_entry = name
                break
        if info_entry:
            info_data = plistlib.loads(zf.read(info_entry))
            if isinstance(info_data, dict):
                bid = str(info_data.get("CFBundleIdentifier") or "").strip()
                ver = str(info_data.get("CFBundleShortVersionString") or "").strip()
                bld = str(info_data.get("CFBundleVersion") or "").strip()
                meta["bundle_id"] = bid or None
                meta["version"] = ver or None
                meta["build"] = bld or None

        prov_entry: typing.Optional[str] = None
        if app_prefix and f"{app_prefix}embedded.mobileprovision" in names:
            prov_entry = f"{app_prefix}embedded.mobileprovision"
        else:
            prov_re = re.compile(r"^Payload/[^/]+\.app/embedded\.mobileprovision$")
            for name in names:
                if prov_re.match(name):
                    prov_entry = name
                    break

        if prov_entry:
            raw = zf.read(prov_entry)
            start = raw.find(b"<?xml")
            if start < 0:
                start = raw.find(b"<plist")
            end = raw.find(b"</plist>", start) if start >= 0 else -1
            if start >= 0 and end >= 0:
                xml_bytes = raw[start : end + len(b"</plist>")]
                profile = plistlib.loads(xml_bytes)
                if isinstance(profile, dict):
                    exp = profile.get("ExpirationDate")
                    if isinstance(exp, datetime.datetime):
                        meta["profile_expiration"] = format_iso_utc(exp)
                    prov_devs = profile.get("ProvisionedDevices")
                    if isinstance(prov_devs, list):
                        meta["provisioned_devices"] = [str(d).strip() for d in prov_devs if str(d).strip()]
                    teams = profile.get("TeamIdentifier")
                    if isinstance(teams, list) and teams:
                        first_team = str(teams[0]).strip()
                        if first_team:
                            meta["team_id"] = first_team
    return meta


def is_denied(identifiers: typing.Iterable[str], denylist: typing.Sequence[str]) -> typing.Optional[str]:
    if not denylist:
        return None
    norm_ids = [ident.strip().lower() for ident in identifiers if ident and ident.strip()]
    for pat in denylist:
        norm_pat = pat.strip().lower()
        if not norm_pat:
            continue
        for ident in norm_ids:
            if fnmatch.fnmatchcase(ident, norm_pat):
                return pat
    return None


def matches_allowlist(candidates: typing.Iterable[str], allowlist: typing.Sequence[str]) -> bool:
    if not allowlist:
        return False
    allowed_set = {entry.strip().lower() for entry in allowlist if entry and entry.strip()}
    for cand in candidates:
        if cand and cand.strip().lower() in allowed_set:
            return True
    return False


def gc_packages(pkg_dir: pathlib.Path, active_filename: str, keep_old: int) -> typing.List[str]:
    if not pkg_dir.exists():
        return []
    keep_old = max(0, keep_old)
    candidates: typing.List[pathlib.Path] = []
    for entry in pkg_dir.iterdir():
        if not entry.is_file():
            continue
        if entry.name.startswith("."):
            continue
        if entry.name == active_filename:
            continue
        candidates.append(entry)
    candidates.sort(key=lambda p: (p.stat().st_mtime, p.name), reverse=True)
    removed: typing.List[str] = []
    for old_file in candidates[keep_old:]:
        try:
            old_file.unlink()
            removed.append(old_file.name)
        except OSError:
            pass
    return removed


def stage_artifact(
    state_dir: pathlib.Path,
    cfg: Config,
    platform: str,
    channel: str,
    file_path: pathlib.Path,
    version: typing.Optional[str] = None,
    build: typing.Optional[str] = None,
    bundle_id: typing.Optional[str] = None,
    expected_sha256: typing.Optional[str] = None,
    target_devices: typing.Optional[typing.Sequence[str]] = None,
    move: bool = False,
    now_fn: typing.Callable[[], datetime.datetime] = utc_now,
    logger: typing.Optional[UpdaterLogger] = None,
) -> typing.Dict[str, typing.Any]:
    if platform not in PLATFORMS:
        raise ValueError(f"Unsupported platform: {platform}")
    if channel not in CHANNELS:
        raise ValueError(f"Unsupported channel: {channel}")
    if not file_path.is_file():
        raise FileNotFoundError(f"Artifact not found: {file_path}")

    actual_sha, size_bytes = compute_sha256(file_path)
    if expected_sha256:
        if expected_sha256.strip().lower() != actual_sha.lower():
            raise ValueError(
                f"SHA-256 mismatch for {file_path}: expected {expected_sha256.strip().lower()}, got {actual_sha}"
            )

    ipa_meta: typing.Dict[str, typing.Any] = {}
    if platform == "ios":
        ipa_meta = inspect_ipa(file_path)

    final_bundle_id = (bundle_id or "").strip() or ipa_meta.get("bundle_id") or None
    final_version = (version or "").strip() or ipa_meta.get("version") or "unknown"
    final_build = (build or "").strip() or ipa_meta.get("build") or "0"

    ext = file_path.suffix or DEFAULT_EXTENSIONS[platform]
    safe_ver = sanitize_filename_part(final_version, "unknown")
    safe_build = sanitize_filename_part(final_build, "0")
    filename = f"{channel}-{safe_ver}-{safe_build}-{actual_sha[:12]}{ext}"

    pkg_dir = state_dir / "packages" / platform
    dst_path = pkg_dir / filename
    atomic_copy_or_move(file_path, dst_path, move=move)

    manifest: typing.Dict[str, typing.Any] = {
        "schema": SCHEMA_VERSION,
        "platform": platform,
        "channel": channel,
        "version": final_version,
        "build": final_build,
        "sha256": actual_sha,
        "size": size_bytes,
        "filename": filename,
        "bundle_id": final_bundle_id,
        "pushed_at": format_iso_utc(now_fn()),
        "target_devices": [d.strip() for d in (target_devices or []) if d and d.strip()],
    }
    if platform == "ios":
        manifest["profile_expiration"] = ipa_meta.get("profile_expiration")
        manifest["provisioned_devices"] = ipa_meta.get("provisioned_devices")
        manifest["team_id"] = ipa_meta.get("team_id")

    atomic_write_json(current_manifest_path(state_dir, platform), manifest)

    # Reset failure backoff for devices targeting an older sha256 so new builds retry immediately.
    state = load_state(state_dir)
    plat_devices = state["devices"].setdefault(platform, {})
    state_changed = False
    for dev_entry in plat_devices.values():
        if not isinstance(dev_entry, dict):
            continue
        if dev_entry.get("last_target_sha256") != actual_sha:
            if (
                dev_entry.get("consecutive_failures")
                or dev_entry.get("next_retry_after") is not None
                or dev_entry.get("last_result") in ("profile_expired", "udid_not_provisioned", "install_failed")
            ):
                dev_entry["consecutive_failures"] = 0
                dev_entry["next_retry_after"] = None
                state_changed = True
    if state_changed or not (state_dir / "state.json").exists():
        save_state(state_dir, state)

    removed = gc_packages(pkg_dir, filename, cfg.keep_old_packages)
    if logger:
        logger.info(
            "staged",
            platform=platform,
            channel=channel,
            version=final_version,
            build=final_build,
            sha256=actual_sha[:12],
            filename=filename,
            gc_removed=len(removed),
        )
    return manifest


def _compute_backoff_minutes(consecutive_failures: int) -> int:
    return min((2 ** max(0, consecutive_failures - 1)) * 15, 240)


def _record_install_failure(
    dev_state: typing.Dict[str, typing.Any],
    target_sha: str,
    now: datetime.datetime,
    error_msg: str,
) -> int:
    prev_failures = (
        int(dev_state.get("consecutive_failures") or 0)
        if dev_state.get("last_target_sha256") == target_sha
        else 0
    )
    failures = prev_failures + 1
    backoff_min = _compute_backoff_minutes(failures)
    dev_state["last_target_sha256"] = target_sha
    dev_state["consecutive_failures"] = failures
    dev_state["next_retry_after"] = format_iso_utc(now + datetime.timedelta(minutes=backoff_min))
    dev_state["last_result"] = "install_failed"
    dev_state["last_error"] = trim_error(error_msg)
    dev_state["last_checked_at"] = format_iso_utc(now)
    return backoff_min


def _record_install_success(
    dev_state: typing.Dict[str, typing.Any],
    manifest: typing.Dict[str, typing.Any],
    now: datetime.datetime,
) -> None:
    now_iso = format_iso_utc(now)
    dev_state["installed_sha256"] = manifest["sha256"]
    dev_state["installed_version"] = manifest.get("version")
    dev_state["installed_build"] = manifest.get("build")
    dev_state["installed_channel"] = manifest.get("channel")
    dev_state["installed_at"] = now_iso
    dev_state["last_target_sha256"] = manifest["sha256"]
    dev_state["consecutive_failures"] = 0
    dev_state["next_retry_after"] = None
    dev_state["last_result"] = "installed"
    dev_state["last_error"] = None
    dev_state["last_checked_at"] = now_iso


def _is_in_backoff(dev_state: typing.Dict[str, typing.Any], target_sha: str, now: datetime.datetime) -> bool:
    if dev_state.get("last_target_sha256") != target_sha:
        return False
    retry_after = dev_state.get("next_retry_after")
    if not retry_after:
        return False
    try:
        return parse_iso_datetime(str(retry_after)) > now
    except ValueError:
        return False


def verify_staged_artifact(
    state_dir: pathlib.Path, platform: str, manifest: typing.Dict[str, typing.Any]
) -> typing.Tuple[typing.Optional[pathlib.Path], typing.Optional[str]]:
    filename = str(manifest.get("filename") or "").strip()
    expected_sha = str(manifest.get("sha256") or "").strip().lower()
    if not filename or not expected_sha:
        return None, "manifest missing filename or sha256"
    artifact_path = state_dir / "packages" / platform / filename
    if not artifact_path.is_file():
        return None, f"staged artifact missing: {artifact_path}"
    actual_sha, _ = compute_sha256(artifact_path)
    if actual_sha.lower() != expected_sha:
        return None, f"sha256 mismatch: expected {expected_sha[:12]}, got {actual_sha[:12]}"
    return artifact_path, None


def run_ios_platform(
    state_dir: pathlib.Path,
    cfg: Config,
    manifest: typing.Dict[str, typing.Any],
    ipa_path: pathlib.Path,
    state: typing.Dict[str, typing.Any],
    now: datetime.datetime,
    dry_run: bool,
    force_launch: bool,
    device_filter: typing.Optional[str],
    run_cmd: CommandRunner,
    logger: UpdaterLogger,
) -> typing.Dict[str, typing.Any]:
    summary: typing.Dict[str, typing.Any] = {"status": "ok", "devices": []}
    if not cfg.ios_devices:
        summary["status"] = "skipped_no_allowlist"
        return summary

    tmp_list_fd, tmp_list_name = tempfile.mkstemp(prefix="devicectl-list-", suffix=".json")
    os.close(tmp_list_fd)
    try:
        res = run_cmd(["xcrun", "devicectl", "list", "devices", "--json-output", tmp_list_name], 15)
        if res.returncode != 0:
            err = trim_error(res.stderr or res.stdout or f"exit {res.returncode}")
            logger.warn("ios_list_failed", error=err)
            summary["status"] = "list_failed"
            summary["error"] = err
            return summary
        try:
            raw_text = pathlib.Path(tmp_list_name).read_text(encoding="utf-8")
            list_data = json.loads(raw_text) if raw_text.strip() else {}
        except (OSError, ValueError) as exc:
            err = trim_error(str(exc))
            logger.warn("ios_list_parse_failed", error=err)
            summary["status"] = "list_parse_failed"
            summary["error"] = err
            return summary
    finally:
        try:
            os.unlink(tmp_list_name)
        except OSError:
            pass

    devices = list_data.get("result", {}).get("devices", [])
    if not isinstance(devices, list):
        devices = []

    target_sha = str(manifest["sha256"])
    target_devices = manifest.get("target_devices") or []
    ios_state = state["devices"].setdefault("ios", {})

    for dev in devices:
        if not isinstance(dev, dict):
            continue
        hp = dev.get("hardwareProperties") or {}
        cp = dev.get("connectionProperties") or {}
        dp = dev.get("deviceProperties") or {}

        if hp.get("platform") != "iOS":
            continue
        if cp.get("pairingState") != "paired":
            continue

        udid = str(hp.get("udid") or "").strip().upper()
        coredevice_id = str(dev.get("identifier") or "").strip()
        name = str(dp.get("name") or "").strip()
        if not udid or not coredevice_id:
            continue

        # Deny ALWAYS wins over allow.
        denied_pat = is_denied([udid, coredevice_id, name], cfg.deploy_denylist)
        if denied_pat is not None:
            logger.info("ios_device_denied", udid=udid, pattern=denied_pat)
            continue

        if not matches_allowlist([udid, coredevice_id], cfg.ios_devices):
            continue

        if target_devices and not matches_allowlist([udid, coredevice_id], target_devices):
            continue

        if device_filter and not matches_allowlist([udid, coredevice_id, name], [device_filter]):
            continue

        dev_state = ios_state.setdefault(udid, {})
        dev_state["udid"] = udid
        dev_state["coredevice_id"] = coredevice_id
        if name:
            dev_state["name"] = name

        if dev_state.get("installed_sha256") == target_sha:
            summary["devices"].append({"id": udid, "name": name, "action": "up_to_date"})
            continue

        # Check iOS provisioning profile expiration before probing/installing.
        profile_exp = manifest.get("profile_expiration")
        if profile_exp:
            try:
                exp_dt = parse_iso_datetime(str(profile_exp))
            except ValueError:
                exp_dt = None
            if exp_dt is not None and exp_dt <= now:
                if not (
                    dev_state.get("last_target_sha256") == target_sha
                    and dev_state.get("last_result") == "profile_expired"
                ):
                    dev_state["last_target_sha256"] = target_sha
                    dev_state["last_result"] = "profile_expired"
                    dev_state["last_error"] = f"provisioning profile expired at {profile_exp}"
                    dev_state["last_checked_at"] = format_iso_utc(now)
                    save_state(state_dir, state)
                    logger.warn("ios_profile_expired", udid=udid, expiration=profile_exp)
                summary["devices"].append({"id": udid, "name": name, "action": "profile_expired"})
                continue

        # Check ProvisionedDevices allowlist inside mobileprovision if present.
        prov_devs = manifest.get("provisioned_devices")
        if prov_devs is not None:
            prov_set = {str(d).strip().upper() for d in prov_devs if str(d).strip()}
            if udid not in prov_set:
                if not (
                    dev_state.get("last_target_sha256") == target_sha
                    and dev_state.get("last_result") == "udid_not_provisioned"
                ):
                    dev_state["last_target_sha256"] = target_sha
                    dev_state["last_result"] = "udid_not_provisioned"
                    dev_state["last_error"] = f"UDID {udid} not in embedded.mobileprovision"
                    dev_state["last_checked_at"] = format_iso_utc(now)
                    save_state(state_dir, state)
                    logger.warn("ios_udid_not_provisioned", udid=udid)
                summary["devices"].append({"id": udid, "name": name, "action": "udid_not_provisioned"})
                continue

        # Check terminal profile errors or exponential backoff for this sha256.
        if dev_state.get("last_target_sha256") == target_sha and dev_state.get("last_result") in (
            "profile_expired",
            "udid_not_provisioned",
        ):
            summary["devices"].append({"id": udid, "name": name, "action": dev_state["last_result"]})
            continue

        if _is_in_backoff(dev_state, target_sha, now):
            summary["devices"].append(
                {
                    "id": udid,
                    "name": name,
                    "action": "backoff",
                    "next_retry_after": dev_state.get("next_retry_after"),
                }
            )
            continue

        # Fast reachability probe.
        tmp_probe_fd, tmp_probe_name = tempfile.mkstemp(prefix="devicectl-probe-", suffix=".json")
        os.close(tmp_probe_fd)
        try:
            probe_res = run_cmd(
                [
                    "xcrun",
                    "devicectl",
                    "device",
                    "info",
                    "details",
                    "--device",
                    coredevice_id,
                    "--timeout",
                    str(cfg.device_probe_timeout_sec),
                    "--json-output",
                    tmp_probe_name,
                ],
                cfg.device_probe_timeout_sec + 5,
            )
        finally:
            try:
                os.unlink(tmp_probe_name)
            except OSError:
                pass

        if probe_res.returncode != 0:
            err = trim_error(probe_res.stderr or probe_res.stdout or "device unreachable")
            dev_state["last_result"] = "offline"
            dev_state["last_error"] = err
            dev_state["last_checked_at"] = format_iso_utc(now)
            # Keep installed_sha256 untouched and do NOT apply long backoff.
            save_state(state_dir, state)
            logger.info("ios_device_offline", udid=udid, error=err)
            summary["devices"].append({"id": udid, "name": name, "action": "offline"})
            continue

        if dry_run:
            logger.info("ios_would_install", udid=udid, sha256=target_sha[:12])
            summary["devices"].append({"id": udid, "name": name, "action": "would_install"})
            continue

        install_res = run_cmd(
            [
                "xcrun",
                "devicectl",
                "device",
                "install",
                "app",
                "--device",
                coredevice_id,
                "--timeout",
                str(cfg.ios_install_timeout_sec),
                str(ipa_path),
            ],
            cfg.ios_install_timeout_sec + 15,
        )

        if install_res.returncode == 0:
            _record_install_success(dev_state, manifest, now)
            save_state(state_dir, state)
            action = "installed"

            bundle_id = str(manifest.get("bundle_id") or "").strip()
            if (force_launch or cfg.launch_ios_after_install) and bundle_id:
                launch_res = run_cmd(
                    [
                        "xcrun",
                        "devicectl",
                        "device",
                        "process",
                        "launch",
                        "--device",
                        coredevice_id,
                        "--timeout",
                        "15",
                        bundle_id,
                    ],
                    20,
                )
                if launch_res.returncode != 0:
                    launch_err = trim_error(launch_res.stderr or launch_res.stdout or f"exit {launch_res.returncode}")
                    dev_state["last_result"] = "installed_launch_deferred"
                    dev_state["last_error"] = launch_err
                    # NEVER revert installed_sha256 on launch failure.
                    save_state(state_dir, state)
                    action = "installed_launch_deferred"
                    logger.warn("ios_launch_deferred", udid=udid, bundle_id=bundle_id, error=launch_err)

            logger.info(
                "ios_installed",
                udid=udid,
                action=action,
                channel=manifest.get("channel"),
                version=manifest.get("version"),
                build=manifest.get("build"),
                sha256=target_sha[:12],
            )
            summary["devices"].append({"id": udid, "name": name, "action": action})
        else:
            err = trim_error(install_res.stderr or install_res.stdout or f"exit {install_res.returncode}")
            backoff_min = _record_install_failure(dev_state, target_sha, now, err)
            save_state(state_dir, state)
            logger.error("ios_install_failed", udid=udid, backoff_min=backoff_min, error=err)
            summary["devices"].append({"id": udid, "name": name, "action": "install_failed", "error": err})

    return summary


def find_adb(which_fn: typing.Callable[[str], typing.Optional[str]] = shutil.which) -> typing.Optional[str]:
    found = which_fn("adb")
    if found:
        return found
    for candidate in (
        "/opt/homebrew/bin/adb",
        "/usr/local/bin/adb",
        os.path.expanduser("~/Library/Android/sdk/platform-tools/adb"),
    ):
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    return None


def run_android_platform(
    state_dir: pathlib.Path,
    cfg: Config,
    manifest: typing.Dict[str, typing.Any],
    apk_path: pathlib.Path,
    state: typing.Dict[str, typing.Any],
    now: datetime.datetime,
    dry_run: bool,
    force_launch: bool,
    device_filter: typing.Optional[str],
    run_cmd: CommandRunner,
    logger: UpdaterLogger,
    which_fn: typing.Callable[[str], typing.Optional[str]] = shutil.which,
) -> typing.Dict[str, typing.Any]:
    summary: typing.Dict[str, typing.Any] = {"status": "ok", "devices": []}
    if not cfg.android_devices:
        summary["status"] = "skipped_no_allowlist"
        return summary

    adb_bin = find_adb(which_fn)
    if not adb_bin:
        summary["status"] = "skipped_no_adb"
        return summary

    target_sha = str(manifest["sha256"])
    target_devices = manifest.get("target_devices") or []

    # Best-effort bounded connect for allowlisted network ip:port devices (not denied).
    for entry in cfg.android_devices:
        if ":" not in entry:
            continue
        if is_denied([entry], cfg.deploy_denylist) is not None:
            continue
        if target_devices and not matches_allowlist([entry], target_devices):
            continue
        if device_filter and not matches_allowlist([entry], [device_filter]):
            continue
        run_cmd([adb_bin, "connect", entry], 4)

    list_res = run_cmd([adb_bin, "devices"], 10)
    if list_res.returncode != 0:
        err = trim_error(list_res.stderr or list_res.stdout or f"exit {list_res.returncode}")
        logger.warn("android_list_failed", error=err)
        summary["status"] = "list_failed"
        summary["error"] = err
        return summary

    online_serials: typing.List[str] = []
    for line in list_res.stdout.splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("List of devices") or stripped.startswith("*"):
            continue
        parts = stripped.split()
        if len(parts) >= 2 and parts[1] == "device":
            online_serials.append(parts[0])

    android_state = state["devices"].setdefault("android", {})

    for serial in online_serials:
        denied_pat = is_denied([serial], cfg.deploy_denylist)
        if denied_pat is not None:
            logger.info("android_device_denied", serial=serial, pattern=denied_pat)
            continue

        if not matches_allowlist([serial], cfg.android_devices):
            continue

        if target_devices and not matches_allowlist([serial], target_devices):
            continue

        if device_filter and not matches_allowlist([serial], [device_filter]):
            continue

        dev_state = android_state.setdefault(serial, {})
        dev_state["serial"] = serial

        if dev_state.get("installed_sha256") == target_sha:
            summary["devices"].append({"id": serial, "action": "up_to_date"})
            continue

        if _is_in_backoff(dev_state, target_sha, now):
            summary["devices"].append(
                {
                    "id": serial,
                    "action": "backoff",
                    "next_retry_after": dev_state.get("next_retry_after"),
                }
            )
            continue

        if dry_run:
            logger.info("android_would_install", serial=serial, sha256=target_sha[:12])
            summary["devices"].append({"id": serial, "action": "would_install"})
            continue

        install_res = run_cmd(
            [adb_bin, "-s", serial, "install", "-r", "-d", str(apk_path)],
            cfg.android_install_timeout_sec,
        )
        output_combined = f"{install_res.stdout}\n{install_res.stderr}"
        install_ok = install_res.returncode == 0 and "Failure [" not in output_combined

        if install_ok:
            _record_install_success(dev_state, manifest, now)
            save_state(state_dir, state)
            action = "installed"

            bundle_id = str(manifest.get("bundle_id") or "").strip()
            if (force_launch or cfg.launch_android_after_install) and bundle_id:
                launch_res = run_cmd(
                    [
                        adb_bin,
                        "-s",
                        serial,
                        "shell",
                        "monkey",
                        "-p",
                        bundle_id,
                        "-c",
                        "android.intent.category.LAUNCHER",
                        "1",
                    ],
                    15,
                )
                if launch_res.returncode != 0:
                    launch_err = trim_error(launch_res.stderr or launch_res.stdout or f"exit {launch_res.returncode}")
                    dev_state["last_result"] = "installed_launch_deferred"
                    dev_state["last_error"] = launch_err
                    save_state(state_dir, state)
                    action = "installed_launch_deferred"
                    logger.warn("android_launch_deferred", serial=serial, bundle_id=bundle_id, error=launch_err)

            logger.info(
                "android_installed",
                serial=serial,
                action=action,
                channel=manifest.get("channel"),
                version=manifest.get("version"),
                build=manifest.get("build"),
                sha256=target_sha[:12],
            )
            summary["devices"].append({"id": serial, "action": action})
        else:
            err = trim_error(install_res.stderr or install_res.stdout or f"exit {install_res.returncode}")
            backoff_min = _record_install_failure(dev_state, target_sha, now, err)
            save_state(state_dir, state)
            logger.error("android_install_failed", serial=serial, backoff_min=backoff_min, error=err)
            summary["devices"].append({"id": serial, "action": "install_failed", "error": err})

    return summary


def run_macos_platform(
    state_dir: pathlib.Path,
    cfg: Config,
    manifest: typing.Dict[str, typing.Any],
    zip_path: pathlib.Path,
    state: typing.Dict[str, typing.Any],
    now: datetime.datetime,
    dry_run: bool,
    force_launch: bool,
    device_filter: typing.Optional[str],
    run_cmd: CommandRunner,
    logger: UpdaterLogger,
    applications_dir: pathlib.Path = pathlib.Path("/Applications"),
) -> typing.Dict[str, typing.Any]:
    summary: typing.Dict[str, typing.Any] = {"status": "ok", "devices": []}
    if not cfg.enable_macos_self_update:
        summary["status"] = "skipped_disabled"
        return summary

    device_key = "local-macos"
    if device_filter and device_filter.strip().lower() != device_key:
        return summary

    target_sha = str(manifest["sha256"])
    macos_state = state["devices"].setdefault("macos", {})
    dev_state = macos_state.setdefault(device_key, {})

    if dev_state.get("installed_sha256") == target_sha:
        summary["devices"].append({"id": device_key, "action": "up_to_date"})
        return summary

    if _is_in_backoff(dev_state, target_sha, now):
        summary["devices"].append(
            {
                "id": device_key,
                "action": "backoff",
                "next_retry_after": dev_state.get("next_retry_after"),
            }
        )
        return summary

    if dry_run:
        logger.info("macos_would_install", sha256=target_sha[:12])
        summary["devices"].append({"id": device_key, "action": "would_install"})
        return summary

    tmp_dir = pathlib.Path(tempfile.mkdtemp(prefix="mypeless-macos-update-"))
    try:
        unzip_res = run_cmd(["ditto", "-xk", str(zip_path), str(tmp_dir)], 120)
        if unzip_res.returncode != 0:
            err = trim_error(unzip_res.stderr or unzip_res.stdout or "ditto unzip failed")
            _record_install_failure(dev_state, target_sha, now, err)
            save_state(state_dir, state)
            logger.error("macos_unzip_failed", error=err)
            summary["devices"].append({"id": device_key, "action": "install_failed", "error": err})
            return summary

        app_candidates = list(tmp_dir.rglob("Mypeless.app"))
        app_path = next((p for p in app_candidates if p.is_dir()), None)
        if app_path is None:
            err = "Mypeless.app not found in macOS update archive"
            _record_install_failure(dev_state, target_sha, now, err)
            save_state(state_dir, state)
            logger.error("macos_app_missing", error=err)
            summary["devices"].append({"id": device_key, "action": "install_failed", "error": err})
            return summary

        verify_res = run_cmd(["codesign", "--verify", "--deep", "--strict", str(app_path)], 60)
        if verify_res.returncode != 0:
            err = trim_error(verify_res.stderr or verify_res.stdout or "codesign verification failed")
            _record_install_failure(dev_state, target_sha, now, err)
            save_state(state_dir, state)
            logger.error("macos_codesign_failed", error=err)
            summary["devices"].append({"id": device_key, "action": "install_failed", "error": err})
            return summary

        # Best-effort quit of running Mypeless instance.
        run_cmd(["osascript", "-e", 'tell application "Mypeless" to quit'], 10)
        run_cmd(["pkill", "-x", "Mypeless"], 5)

        dest_app = applications_dir / "Mypeless.app"
        staged_new = applications_dir / f".Mypeless.app.new.{os.getpid()}"
        backup_old = applications_dir / f".Mypeless.app.old.{os.getpid()}"

        try:
            if staged_new.exists():
                shutil.rmtree(staged_new)
            copy_res = run_cmd(["ditto", str(app_path), str(staged_new)], 120)
            if copy_res.returncode != 0:
                raise RuntimeError(trim_error(copy_res.stderr or copy_res.stdout or "ditto copy failed"))
            if backup_old.exists():
                shutil.rmtree(backup_old)
            had_old = dest_app.exists()
            if had_old:
                os.replace(str(dest_app), str(backup_old))
            try:
                os.replace(str(staged_new), str(dest_app))
            except Exception:
                if had_old and backup_old.exists() and not dest_app.exists():
                    os.replace(str(backup_old), str(dest_app))
                raise
            if backup_old.exists():
                shutil.rmtree(backup_old, ignore_errors=True)
        except Exception as exc:
            if staged_new.exists():
                shutil.rmtree(staged_new, ignore_errors=True)
            err = trim_error(str(exc))
            _record_install_failure(dev_state, target_sha, now, err)
            save_state(state_dir, state)
            logger.error("macos_swap_failed", error=err)
            summary["devices"].append({"id": device_key, "action": "install_failed", "error": err})
            return summary

        _record_install_success(dev_state, manifest, now)
        save_state(state_dir, state)
        action = "installed"

        if force_launch or cfg.launch_macos_after_install:
            launch_res = run_cmd(["open", "-a", str(dest_app)], 15)
            if launch_res.returncode != 0:
                launch_err = trim_error(launch_res.stderr or launch_res.stdout or f"exit {launch_res.returncode}")
                dev_state["last_result"] = "installed_launch_deferred"
                dev_state["last_error"] = launch_err
                save_state(state_dir, state)
                action = "installed_launch_deferred"
                logger.warn("macos_launch_deferred", error=launch_err)

        logger.info(
            "macos_installed",
            action=action,
            channel=manifest.get("channel"),
            version=manifest.get("version"),
            build=manifest.get("build"),
            sha256=target_sha[:12],
        )
        summary["devices"].append({"id": device_key, "action": action})
        return summary
    finally:
        shutil.rmtree(tmp_dir, ignore_errors=True)


def run_queue(
    state_dir: pathlib.Path,
    cfg: Config,
    force: bool = False,
    dry_run: bool = False,
    platform: str = "all",
    force_launch: bool = False,
    device_filter: typing.Optional[str] = None,
    now_fn: typing.Callable[[], datetime.datetime] = utc_now,
    run_cmd: CommandRunner = default_run_cmd,
    which_fn: typing.Callable[[str], typing.Optional[str]] = shutil.which,
    applications_dir: pathlib.Path = pathlib.Path("/Applications"),
) -> typing.Dict[str, typing.Any]:
    logger = UpdaterLogger(cfg.log_dir)
    lock_fh = acquire_queue_lock(state_dir)
    if lock_fh is None:
        logger.info("already_running")
        return {"status": "already_running", "platforms": {}}

    try:
        now = now_fn()
        holidays = load_holidays(cfg.holidays_file, logger=logger)
        allowed, reason, schedule_details = evaluate_schedule(now, cfg, holidays)

        result: typing.Dict[str, typing.Any] = {
            "status": "ok",
            "forced": force,
            "dry_run": dry_run,
            "schedule": {
                "allowed": allowed,
                "reason": reason,
                **schedule_details,
            },
            "platforms": {},
        }

        if not force and not allowed:
            logger.info("schedule_skip", reason=reason, local_time=schedule_details["local_time"])
            result["status"] = f"skipped_{reason}"
            return result

        state = load_state(state_dir)
        selected_platforms = PLATFORMS if platform == "all" else (platform,)

        for plat in selected_platforms:
            manifest = load_current_manifest(state_dir, plat)
            if manifest is None:
                result["platforms"][plat] = {"status": "no_staged_package", "devices": []}
                continue

            if plat == "macos" and not cfg.enable_macos_self_update:
                result["platforms"][plat] = {"status": "skipped_disabled", "devices": []}
                continue

            artifact_path, verify_err = verify_staged_artifact(state_dir, plat, manifest)
            if verify_err or artifact_path is None:
                logger.error("artifact_corrupt", platform=plat, error=verify_err)
                result["platforms"][plat] = {
                    "status": "artifact_corrupt",
                    "error": verify_err,
                    "devices": [],
                }
                continue

            if plat == "ios":
                result["platforms"][plat] = run_ios_platform(
                    state_dir=state_dir,
                    cfg=cfg,
                    manifest=manifest,
                    ipa_path=artifact_path,
                    state=state,
                    now=now,
                    dry_run=dry_run,
                    force_launch=force_launch,
                    device_filter=device_filter,
                    run_cmd=run_cmd,
                    logger=logger,
                )
            elif plat == "android":
                result["platforms"][plat] = run_android_platform(
                    state_dir=state_dir,
                    cfg=cfg,
                    manifest=manifest,
                    apk_path=artifact_path,
                    state=state,
                    now=now,
                    dry_run=dry_run,
                    force_launch=force_launch,
                    device_filter=device_filter,
                    run_cmd=run_cmd,
                    logger=logger,
                    which_fn=which_fn,
                )
            elif plat == "macos":
                result["platforms"][plat] = run_macos_platform(
                    state_dir=state_dir,
                    cfg=cfg,
                    manifest=manifest,
                    zip_path=artifact_path,
                    state=state,
                    now=now,
                    dry_run=dry_run,
                    force_launch=force_launch,
                    device_filter=device_filter,
                    run_cmd=run_cmd,
                    logger=logger,
                    applications_dir=applications_dir,
                )

        return result
    finally:
        release_queue_lock(lock_fh)


def build_status_report(
    state_dir: pathlib.Path,
    cfg: Config,
    now_fn: typing.Callable[[], datetime.datetime] = utc_now,
) -> typing.Dict[str, typing.Any]:
    now = now_fn()
    holidays = load_holidays(cfg.holidays_file)
    allowed, reason, schedule_details = evaluate_schedule(now, cfg, holidays)
    state = load_state(state_dir)

    staged: typing.Dict[str, typing.Any] = {}
    devices_report: typing.Dict[str, typing.List[typing.Dict[str, typing.Any]]] = {}

    for plat in PLATFORMS:
        manifest = load_current_manifest(state_dir, plat)
        if manifest is not None:
            pkg_path = state_dir / "packages" / plat / str(manifest.get("filename") or "")
            entry: typing.Dict[str, typing.Any] = {
                "channel": manifest.get("channel"),
                "version": manifest.get("version"),
                "build": manifest.get("build"),
                "sha256": manifest.get("sha256"),
                "sha256_short": str(manifest.get("sha256") or "")[:12],
                "filename": manifest.get("filename"),
                "bundle_id": manifest.get("bundle_id"),
                "pushed_at": manifest.get("pushed_at"),
                "file_exists": pkg_path.is_file(),
            }
            if plat == "ios":
                entry["profile_expiration"] = manifest.get("profile_expiration")
                prov = manifest.get("provisioned_devices")
                entry["provisioned_device_count"] = len(prov) if isinstance(prov, list) else None
                entry["team_id"] = manifest.get("team_id")
            staged[plat] = entry
        else:
            staged[plat] = None

        plat_state = state["devices"].get(plat, {})
        target_sha = manifest.get("sha256") if manifest else None
        rows: typing.List[typing.Dict[str, typing.Any]] = []
        seen_keys: typing.Set[str] = set()

        for dev_id, info in sorted(plat_state.items()):
            if not isinstance(info, dict):
                continue
            seen_keys.add(dev_id.lower())
            if target_sha is None:
                sync_state = "idle"
            elif info.get("installed_sha256") == target_sha:
                sync_state = "up_to_date"
            else:
                sync_state = "pending"
            rows.append(
                {
                    "id": dev_id,
                    "name": info.get("name"),
                    "sync_state": sync_state,
                    "installed_channel": info.get("installed_channel"),
                    "installed_version": info.get("installed_version"),
                    "installed_build": info.get("installed_build"),
                    "installed_sha256_short": str(info.get("installed_sha256") or "")[:12] or None,
                    "installed_at": info.get("installed_at"),
                    "last_result": info.get("last_result"),
                    "last_error": info.get("last_error"),
                    "next_retry_after": info.get("next_retry_after"),
                }
            )

        # Include allowlisted devices not yet recorded in state.json.
        allowlist = (
            cfg.ios_devices
            if plat == "ios"
            else (cfg.android_devices if plat == "android" else (["local-macos"] if cfg.enable_macos_self_update else []))
        )
        for allowed_id in allowlist:
            # Skip if already matched by UDID or CoreDevice ID in state.
            norm = allowed_id.strip().lower()
            already_present = norm in seen_keys or any(
                str(v.get("coredevice_id") or "").strip().lower() == norm
                for v in plat_state.values()
                if isinstance(v, dict)
            )
            if already_present:
                continue
            rows.append(
                {
                    "id": allowed_id,
                    "name": None,
                    "sync_state": "pending" if target_sha else "idle",
                    "installed_channel": None,
                    "installed_version": None,
                    "installed_build": None,
                    "installed_sha256_short": None,
                    "installed_at": None,
                    "last_result": "never_seen",
                    "last_error": None,
                    "next_retry_after": None,
                }
            )
        devices_report[plat] = rows

    return {
        "state_dir": str(state_dir),
        "config_path": cfg.config_path,
        "schedule": {"allowed": allowed, "reason": reason, **schedule_details},
        "staged": staged,
        "devices": devices_report,
    }


def format_status_human(report: typing.Dict[str, typing.Any]) -> str:
    lines: typing.List[str] = []
    sched = report["schedule"]
    gate_str = "ALLOWED" if sched["allowed"] else f"BLOCKED ({sched['reason']})"
    lines.append(
        f"Schedule: {sched['local_time']} ({sched['timezone']}, {sched['weekday']}) -> {gate_str} "
        f"[window {sched['window_start_hour']:02d}:00-{sched['window_end_hour']:02d}:00, "
        f"skip_weekends={str(sched['skip_weekends']).lower()}]"
    )
    lines.append(f"State dir: {report['state_dir']}")
    if report.get("config_path"):
        lines.append(f"Config:    {report['config_path']}")

    lines.append("")
    lines.append("Staged packages:")
    for plat in PLATFORMS:
        pkg = report["staged"].get(plat)
        if not pkg:
            lines.append(f"  - {plat}: (none)")
            continue
        extra = ""
        if plat == "ios":
            exp = pkg.get("profile_expiration") or "unknown"
            cnt = pkg.get("provisioned_device_count")
            cnt_str = str(cnt) if cnt is not None else "all/unspecified"
            extra = f" | profile_exp={exp} provisioned={cnt_str}"
        missing_flag = "" if pkg.get("file_exists") else " [FILE MISSING]"
        lines.append(
            f"  - {plat}: channel={pkg['channel']} v{pkg['version']} ({pkg['build']}) "
            f"sha={pkg['sha256_short']} pushed={pkg['pushed_at']}{extra}{missing_flag}"
        )

    lines.append("")
    lines.append("Devices:")
    any_dev = False
    for plat in PLATFORMS:
        rows = report["devices"].get(plat) or []
        if not rows:
            continue
        any_dev = True
        lines.append(f"  [{plat}]")
        for row in rows:
            name_part = f" ({row['name']})" if row.get("name") else ""
            err_part = f" err={row['last_error']}" if row.get("last_error") else ""
            retry_part = f" retry_after={row['next_retry_after']}" if row.get("next_retry_after") else ""
            lines.append(
                f"    - {row['id']}{name_part}: {row['sync_state']} "
                f"last_result={row.get('last_result') or '-'}{retry_part}{err_part}"
            )
    if not any_dev:
        lines.append("  (none configured or recorded)")
    return "\n".join(lines)


def build_launch_agent_plist(
    script_path: pathlib.Path,
    log_dir: pathlib.Path,
    interval: int = 900,
    state_dir: typing.Optional[str] = None,
    config_path: typing.Optional[str] = None,
) -> typing.Dict[str, typing.Any]:
    program_args = ["/usr/bin/python3", str(script_path.resolve())]
    if state_dir:
        program_args.extend(["--state-dir", str(expand_path(state_dir))])
    if config_path:
        program_args.extend(["--config", str(expand_path(config_path))])
    program_args.append("run")

    launchd_log = str(log_dir / "launchd.log")
    return {
        "Label": LAUNCH_AGENT_LABEL,
        "ProgramArguments": program_args,
        "StartInterval": int(interval),
        "RunAtLoad": False,
        "Nice": 5,
        "ProcessType": "Background",
        "EnvironmentVariables": {"PATH": LAUNCHD_PATH},
        "StandardOutPath": launchd_log,
        "StandardErrorPath": launchd_log,
    }


def install_agent(
    cfg: Config,
    interval: int = 900,
    plist_path_str: typing.Optional[str] = None,
    explicit_state_dir: typing.Optional[str] = None,
    explicit_config: typing.Optional[str] = None,
    run_cmd: CommandRunner = default_run_cmd,
) -> pathlib.Path:
    plist_path = expand_path(plist_path_str or DEFAULT_PLIST_PATH)
    log_dir = expand_path(cfg.log_dir)
    log_dir.mkdir(parents=True, exist_ok=True)
    plist_path.parent.mkdir(parents=True, exist_ok=True)

    plist_obj = build_launch_agent_plist(
        script_path=pathlib.Path(__file__).resolve(),
        log_dir=log_dir,
        interval=interval,
        state_dir=explicit_state_dir,
        config_path=explicit_config,
    )
    atomic_write_bytes(plist_path, plistlib.dumps(plist_obj, fmt=plistlib.FMT_XML))

    uid = os.getuid()
    domain = f"gui/{uid}"
    run_cmd(["launchctl", "bootout", domain, str(plist_path)], 15)
    boot_res = run_cmd(["launchctl", "bootstrap", domain, str(plist_path)], 15)
    if boot_res.returncode != 0:
        raise RuntimeError(
            f"launchctl bootstrap failed ({boot_res.returncode}): {trim_error(boot_res.stderr or boot_res.stdout)}"
        )
    return plist_path


def uninstall_agent(
    plist_path_str: typing.Optional[str] = None,
    run_cmd: CommandRunner = default_run_cmd,
) -> pathlib.Path:
    plist_path = expand_path(plist_path_str or DEFAULT_PLIST_PATH)
    uid = os.getuid()
    domain = f"gui/{uid}"
    run_cmd(["launchctl", "bootout", domain, str(plist_path)], 15)
    if plist_path.exists():
        plist_path.unlink()
    return plist_path


def build_arg_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="mypeless-update-queue.py",
        description="Offline device update queue for Mypeless (.ipa / .apk / macOS .zip).",
    )
    parser.add_argument(
        "--state-dir",
        default=None,
        help=f"Queue state directory (default: env UPDATER_STATE_DIR or {DEFAULT_STATE_DIR})",
    )
    parser.add_argument(
        "--config",
        default=None,
        help=f"Config env file (default: env UPDATER_CONFIG or {DEFAULT_CONFIG_PATH})",
    )

    sub = parser.add_subparsers(dest="command", required=True)

    p_stage = sub.add_parser("stage", help="Stage a release or dev artifact into the queue")
    p_stage.add_argument("--platform", required=True, choices=PLATFORMS)
    p_stage.add_argument("--channel", required=True, choices=CHANNELS)
    p_stage.add_argument("--file", required=True, dest="file_path")
    p_stage.add_argument("--version", default=None)
    p_stage.add_argument("--build", default=None)
    p_stage.add_argument("--bundle-id", default=None)
    p_stage.add_argument("--sha256", default=None)
    p_stage.add_argument("--target-devices", default=None, help="Optional comma-separated device filter")
    p_stage.add_argument("--move", action="store_true", help="Move file instead of copying")

    p_run = sub.add_parser("run", help="Run the update queue against connected allowlisted devices")
    p_run.add_argument("--force", action="store_true", help="Bypass Singapore schedule and holiday gate")
    p_run.add_argument("--dry-run", action="store_true", help="Probe devices without installing")
    p_run.add_argument("--platform", default="all", choices=("all",) + PLATFORMS)
    p_run.add_argument("--launch", action="store_true", help="Attempt to launch apps after install")
    p_run.add_argument("--device", default=None, help="Target a single allowlisted device ID/name")
    p_run.add_argument("--json", action="store_true", dest="as_json", help="Print JSON summary")

    p_status = sub.add_parser("status", help="Show schedule gate, staged packages, and device state")
    p_status.add_argument("--json", action="store_true", dest="as_json", help="Print JSON output")

    p_inst = sub.add_parser("install-agent", help="Install and load the 15-minute LaunchAgent")
    p_inst.add_argument("--interval", type=int, default=900, help="StartInterval in seconds (default: 900)")
    p_inst.add_argument("--plist", default=None, help=f"Override plist path (default: {DEFAULT_PLIST_PATH})")

    p_uninst = sub.add_parser("uninstall-agent", help="Unload and remove the LaunchAgent")
    p_uninst.add_argument("--plist", default=None, help=f"Override plist path (default: {DEFAULT_PLIST_PATH})")

    return parser


def resolve_state_dir(explicit: typing.Optional[str]) -> pathlib.Path:
    if explicit:
        return expand_path(explicit)
    env_dir = os.environ.get("UPDATER_STATE_DIR", "").strip()
    if env_dir:
        return expand_path(env_dir)
    return expand_path(DEFAULT_STATE_DIR)


def main(argv: typing.Optional[typing.Sequence[str]] = None) -> int:
    parser = build_arg_parser()
    args = parser.parse_args(argv)

    state_dir = resolve_state_dir(args.state_dir)
    cfg = load_config(args.config)
    logger = UpdaterLogger(cfg.log_dir)

    if args.command == "stage":
        try:
            manifest = stage_artifact(
                state_dir=state_dir,
                cfg=cfg,
                platform=args.platform,
                channel=args.channel,
                file_path=expand_path(args.file_path),
                version=args.version,
                build=args.build,
                bundle_id=args.bundle_id,
                expected_sha256=args.sha256,
                target_devices=parse_csv(args.target_devices or ""),
                move=args.move,
                logger=logger,
            )
        except Exception as exc:
            print(f"Error staging artifact: {exc}", file=sys.stderr)
            return 1
        print(
            f"Staged {manifest['platform']} ({manifest['channel']}) "
            f"v{manifest['version']} ({manifest['build']}) "
            f"sha256={manifest['sha256'][:12]} -> {manifest['filename']}"
        )
        return 0

    if args.command == "run":
        result = run_queue(
            state_dir=state_dir,
            cfg=cfg,
            force=args.force,
            dry_run=args.dry_run,
            platform=args.platform,
            force_launch=args.launch,
            device_filter=args.device,
        )
        if args.as_json:
            print(json.dumps(result, indent=2, ensure_ascii=False))
        else:
            status = result["status"]
            if status == "already_running":
                print("already_running")
            elif status.startswith("skipped_"):
                sched = result["schedule"]
                print(f"Skipped ({sched['reason']}): {sched['local_time']} {sched['timezone']}")
            else:
                parts = []
                for plat, info in result["platforms"].items():
                    devs = info.get("devices") or []
                    if devs:
                        dev_str = ", ".join(f"{d['id']}={d['action']}" for d in devs)
                        parts.append(f"{plat}: {dev_str}")
                    else:
                        parts.append(f"{plat}: {info.get('status')}")
                print(" | ".join(parts) if parts else "ok")
        return 0

    if args.command == "status":
        report = build_status_report(state_dir, cfg)
        if args.as_json:
            print(json.dumps(report, indent=2, ensure_ascii=False))
        else:
            print(format_status_human(report))
        return 0

    if args.command == "install-agent":
        try:
            plist_path = install_agent(
                cfg=cfg,
                interval=args.interval,
                plist_path_str=args.plist,
                explicit_state_dir=args.state_dir,
                explicit_config=args.config,
            )
        except Exception as exc:
            print(f"Error installing LaunchAgent: {exc}", file=sys.stderr)
            return 1
        print(f"Installed LaunchAgent ({LAUNCH_AGENT_LABEL}, interval={args.interval}s): {plist_path}")
        return 0

    if args.command == "uninstall-agent":
        plist_path = uninstall_agent(plist_path_str=args.plist)
        print(f"Uninstalled LaunchAgent ({LAUNCH_AGENT_LABEL}): {plist_path}")
        return 0

    return 2


if __name__ == "__main__":
    sys.exit(main())

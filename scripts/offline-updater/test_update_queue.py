#!/usr/bin/env python3
"""Comprehensive unittest suite for Mypeless offline device update queue."""

from __future__ import annotations

import datetime
import fcntl
import importlib.util
import json
import os
import pathlib
import plistlib
import random
import stat
import subprocess
import sys
import tempfile
import typing
import unittest
import zipfile
import zoneinfo

SCRIPT_DIR = pathlib.Path(__file__).resolve().parent
QUEUE_SCRIPT = SCRIPT_DIR / "mypeless-update-queue.py"
PUSH_SCRIPT = SCRIPT_DIR / "push-to-updater.sh"


def _load_queue_module():
    spec = importlib.util.spec_from_file_location("mypeless_update_queue", str(QUEUE_SCRIPT))
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


uq = _load_queue_module()
SGT = zoneinfo.ZoneInfo("Asia/Singapore")
UTC = datetime.timezone.utc

# Strictly synthetic placeholder device IDs / IPs (RFC 5737 TEST-NET-1).
UDID_A = "00000000-0000000000000001"
UDID_B = "00000000-0000000000000002"
UDID_DENIED = "00000000-0000000000009999"
UDID_UNALLOWED = "00000000-0000000000008888"
UDID_WATCH = "00000000-0000000000007777"

COREDEV_A = "11111111-2222-3333-4444-000000000001"
COREDEV_B = "11111111-2222-3333-4444-000000000002"
COREDEV_DENIED = "11111111-2222-3333-4444-000000009999"
COREDEV_UNALLOWED = "11111111-2222-3333-4444-000000008888"
COREDEV_WATCH = "11111111-2222-3333-4444-000000007777"

ANDROID_IP = "192.0.2.10:5555"
ANDROID_USB = "EXAMPLE-SERIAL-0001"
ANDROID_DENIED = "192.0.2.99:5555"
ANDROID_UNALLOWED = "EXAMPLE-SERIAL-9999"


def make_synthetic_ipa(
    path: pathlib.Path,
    bundle_id: str = "com.example.mypeless.remote",
    version: str = "1.2.3",
    build: str = "45",
    expiration: typing.Optional[datetime.datetime] = None,
    provisioned_devices: typing.Optional[typing.List[str]] = None,
    team_id: str = "EXAMPLE123",
    payload_salt: bytes = b"v1",
) -> pathlib.Path:
    if expiration is None:
        expiration = datetime.datetime(2028, 6, 1, 0, 0, 0, tzinfo=UTC)
    if provisioned_devices is None:
        provisioned_devices = [UDID_A, UDID_B]

    info_plist = plistlib.dumps(
        {
            "CFBundleIdentifier": bundle_id,
            "CFBundleShortVersionString": version,
            "CFBundleVersion": build,
        },
        fmt=plistlib.FMT_BINARY,
    )
    profile_dict: typing.Dict[str, typing.Any] = {
        "ExpirationDate": expiration.astimezone(UTC).replace(tzinfo=None),
        "TeamIdentifier": [team_id],
        "Name": "Synthetic Test Profile",
    }
    if provisioned_devices is not None:
        profile_dict["ProvisionedDevices"] = provisioned_devices
    profile_xml = plistlib.dumps(profile_dict, fmt=plistlib.FMT_XML)
    # Simulate DER/CMS envelope bytes before and after embedded XML plist.
    cms_wrapped = b"\x30\x82\x05\x00\x06\x09CMSHEADER" + profile_xml + b"\x00\x01\x02CMSSIGFOOTER"

    with zipfile.ZipFile(path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        zf.writestr("Payload/MypelessRemote.app/Info.plist", info_plist)
        zf.writestr("Payload/MypelessRemote.app/embedded.mobileprovision", cms_wrapped)
        zf.writestr("Payload/MypelessRemote.app/AppBinary", b"FAKEBIN-" + payload_salt)
        # Nested plugin plist should NOT shadow main app Info.plist.
        nested_plist = plistlib.dumps(
            {
                "CFBundleIdentifier": bundle_id + ".keyboard",
                "CFBundleShortVersionString": "9.9.9",
                "CFBundleVersion": "999",
            },
            fmt=plistlib.FMT_XML,
        )
        zf.writestr("Payload/MypelessRemote.app/PlugIns/Keyboard.appex/Info.plist", nested_plist)
    return path


def make_devicectl_device(
    udid: str,
    coredevice_id: str,
    name: str,
    platform: str = "iOS",
    pairing_state: str = "paired",
) -> typing.Dict[str, typing.Any]:
    return {
        "identifier": coredevice_id,
        "hardwareProperties": {
            "platform": platform,
            "udid": udid,
        },
        "connectionProperties": {
            "pairingState": pairing_state,
        },
        "deviceProperties": {
            "name": name,
        },
    }


class FakeCommandRunner:
    """Deterministic fake runner for xcrun devicectl / adb / macOS commands."""

    def __init__(
        self,
        ios_devices: typing.Optional[typing.List[typing.Dict[str, typing.Any]]] = None,
        ios_probe_rc: typing.Optional[typing.Dict[str, int]] = None,
        ios_install_rc: typing.Optional[typing.Dict[str, int]] = None,
        ios_launch_rc: typing.Optional[typing.Dict[str, int]] = None,
        android_online: typing.Optional[typing.List[str]] = None,
        android_install_rc: typing.Optional[typing.Dict[str, int]] = None,
        android_launch_rc: typing.Optional[typing.Dict[str, int]] = None,
    ) -> None:
        self.ios_devices = list(ios_devices or [])
        self.ios_probe_rc = dict(ios_probe_rc or {})
        self.ios_install_rc = dict(ios_install_rc or {})
        self.ios_launch_rc = dict(ios_launch_rc or {})
        self.android_online = list(android_online or [])
        self.android_install_rc = dict(android_install_rc or {})
        self.android_launch_rc = dict(android_launch_rc or {})
        self.calls: typing.List[typing.List[str]] = []

    def __call__(self, cmd: typing.Sequence[str], timeout: int) -> uq.CmdResult:
        cmd_list = list(cmd)
        self.calls.append(cmd_list)

        if len(cmd_list) >= 4 and cmd_list[:4] == ["xcrun", "devicectl", "list", "devices"]:
            out_idx = cmd_list.index("--json-output") + 1
            pathlib.Path(cmd_list[out_idx]).write_text(
                json.dumps({"result": {"devices": self.ios_devices}}), encoding="utf-8"
            )
            return uq.CmdResult(returncode=0)

        if len(cmd_list) >= 5 and cmd_list[:5] == ["xcrun", "devicectl", "device", "info", "details"]:
            dev_id = cmd_list[cmd_list.index("--device") + 1]
            rc = self.ios_probe_rc.get(dev_id, 0)
            if rc == 0:
                out_idx = cmd_list.index("--json-output") + 1
                pathlib.Path(cmd_list[out_idx]).write_text("{}", encoding="utf-8")
                return uq.CmdResult(returncode=0)
            return uq.CmdResult(returncode=rc, stderr="Timed out waiting for device response")

        if len(cmd_list) >= 5 and cmd_list[:5] == ["xcrun", "devicectl", "device", "install", "app"]:
            dev_id = cmd_list[cmd_list.index("--device") + 1]
            rc = self.ios_install_rc.get(dev_id, 0)
            return uq.CmdResult(returncode=rc, stderr="" if rc == 0 else "Install failed: mock error")

        if len(cmd_list) >= 5 and cmd_list[:5] == ["xcrun", "devicectl", "device", "process", "launch"]:
            dev_id = cmd_list[cmd_list.index("--device") + 1]
            rc = self.ios_launch_rc.get(dev_id, 0)
            return uq.CmdResult(
                returncode=rc,
                stderr="" if rc == 0 else "The device is locked or provisioning profile is not trusted",
            )

        if cmd_list and os.path.basename(cmd_list[0]) == "adb":
            if len(cmd_list) >= 2 and cmd_list[1] == "connect":
                return uq.CmdResult(returncode=0, stdout=f"connected to {cmd_list[2]}\n")
            if len(cmd_list) >= 2 and cmd_list[1] == "devices":
                lines = ["List of devices attached"]
                for serial in self.android_online:
                    lines.append(f"{serial}\tdevice")
                return uq.CmdResult(returncode=0, stdout="\n".join(lines) + "\n")
            if len(cmd_list) >= 4 and cmd_list[1] == "-s" and cmd_list[3] == "install":
                serial = cmd_list[2]
                rc = self.android_install_rc.get(serial, 0)
                return uq.CmdResult(
                    returncode=rc,
                    stdout="Success\n" if rc == 0 else "",
                    stderr="" if rc == 0 else "adb: failed to install",
                )
            if len(cmd_list) >= 4 and cmd_list[1] == "-s" and cmd_list[3] == "shell":
                serial = cmd_list[2]
                rc = self.android_launch_rc.get(serial, 0)
                return uq.CmdResult(returncode=rc, stderr="" if rc == 0 else "monkey failed")

        return uq.CmdResult(returncode=0)


class ScheduleAndHolidayTests(unittest.TestCase):
    def test_singapore_overnight_window_boundaries(self) -> None:
        cfg = uq.Config(window_start_hour=20, window_end_hour=10, skip_weekends=False)
        holidays: typing.Set[str] = set()
        # 2027-01-05 is a non-holiday Tuesday in SGT.
        cases = [
            (datetime.datetime(2027, 1, 5, 19, 59, tzinfo=SGT), False, "outside_window"),
            (datetime.datetime(2027, 1, 5, 20, 0, tzinfo=SGT), True, "allowed"),
            (datetime.datetime(2027, 1, 5, 23, 59, tzinfo=SGT), True, "allowed"),
            (datetime.datetime(2027, 1, 6, 0, 0, tzinfo=SGT), True, "allowed"),
            (datetime.datetime(2027, 1, 6, 9, 59, tzinfo=SGT), True, "allowed"),
            (datetime.datetime(2027, 1, 6, 10, 0, tzinfo=SGT), False, "outside_window"),
            # UTC inputs auto-converted to Asia/Singapore (+08:00):
            # 11:59 UTC == 19:59 SGT (blocked); 12:00 UTC == 20:00 SGT (allowed)
            (datetime.datetime(2027, 1, 5, 11, 59, tzinfo=UTC), False, "outside_window"),
            (datetime.datetime(2027, 1, 5, 12, 0, tzinfo=UTC), True, "allowed"),
            # 01:59 UTC == 09:59 SGT (allowed); 02:00 UTC == 10:00 SGT (blocked)
            (datetime.datetime(2027, 1, 6, 1, 59, tzinfo=UTC), True, "allowed"),
            (datetime.datetime(2027, 1, 6, 2, 0, tzinfo=UTC), False, "outside_window"),
        ]
        for dt, want_allowed, want_reason in cases:
            with self.subTest(dt=dt.isoformat()):
                allowed, reason, _details = uq.evaluate_schedule(dt, cfg, holidays)
                self.assertEqual(allowed, want_allowed)
                self.assertEqual(reason, want_reason)

    def test_daytime_and_24h_windows(self) -> None:
        dt_midday = datetime.datetime(2027, 1, 5, 13, 0, tzinfo=SGT)
        dt_night = datetime.datetime(2027, 1, 5, 22, 0, tzinfo=SGT)

        day_cfg = uq.Config(window_start_hour=9, window_end_hour=17)
        self.assertEqual(uq.evaluate_schedule(dt_midday, day_cfg, set())[:2], (True, "allowed"))
        self.assertEqual(uq.evaluate_schedule(dt_night, day_cfg, set())[:2], (False, "outside_window"))

        always_cfg = uq.Config(window_start_hour=0, window_end_hour=0)
        self.assertEqual(uq.evaluate_schedule(dt_midday, always_cfg, set())[:2], (True, "allowed"))
        self.assertEqual(uq.evaluate_schedule(dt_night, always_cfg, set())[:2], (True, "allowed"))

    def test_singapore_public_holidays_and_custom_overrides(self) -> None:
        cfg = uq.Config(window_start_hour=20, window_end_hour=10, skip_weekends=False)
        holidays = uq.load_holidays(None)

        # Built-in 2027-01-01 (New Year's Day) -> blocked even inside 20:00-10:00.
        self.assertEqual(
            uq.evaluate_schedule(datetime.datetime(2027, 1, 1, 21, 0, tzinfo=SGT), cfg, holidays)[:2],
            (False, "public_holiday"),
        )
        # Built-in 2027-02-08 (CNY observed Monday-in-lieu) -> blocked.
        self.assertEqual(
            uq.evaluate_schedule(datetime.datetime(2027, 2, 8, 21, 0, tzinfo=SGT), cfg, holidays)[:2],
            (False, "public_holiday"),
        )
        # 2027-01-02 (Saturday, non-holiday) -> allowed when SKIP_WEEKENDS=false.
        self.assertEqual(
            uq.evaluate_schedule(datetime.datetime(2027, 1, 2, 21, 0, tzinfo=SGT), cfg, holidays)[:2],
            (True, "allowed"),
        )
        # Same Saturday blocked when SKIP_WEEKENDS=true.
        cfg_no_wknd = uq.Config(window_start_hour=20, window_end_hour=10, skip_weekends=True)
        self.assertEqual(
            uq.evaluate_schedule(datetime.datetime(2027, 1, 2, 21, 0, tzinfo=SGT), cfg_no_wknd, holidays)[:2],
            (False, "weekend"),
        )

        # Custom sg-holidays.txt overlay: add 2027-01-05, exclude 2027-01-01, ignore malformed lines.
        with tempfile.TemporaryDirectory() as tmp:
            hfile = pathlib.Path(tmp) / "sg-holidays.txt"
            hfile.write_text(
                "\n".join(
                    [
                        "# Custom overrides",
                        "2027-01-05 # company blackout",
                        "!2027-01-01 # allow New Year override",
                        "not-a-date",
                        "2027-02-31 # impossible calendar date",
                    ]
                )
                + "\n",
                encoding="utf-8",
            )
            custom_holidays = uq.load_holidays(str(hfile))
            self.assertEqual(
                uq.evaluate_schedule(datetime.datetime(2027, 1, 5, 21, 0, tzinfo=SGT), cfg, custom_holidays)[:2],
                (False, "public_holiday"),
            )
            self.assertEqual(
                uq.evaluate_schedule(datetime.datetime(2027, 1, 1, 21, 0, tzinfo=SGT), cfg, custom_holidays)[:2],
                (True, "allowed"),
            )


class QueueExecutionTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)
        self.state_dir = self.root / "state"
        self.log_dir = self.root / "logs"
        self.artifacts_dir = self.root / "artifacts"
        self.artifacts_dir.mkdir(parents=True, exist_ok=True)
        # Non-holiday SGT 21:00 (inside 20:00-10:00 window).
        self.allowed_now = datetime.datetime(2027, 1, 5, 21, 0, 0, tzinfo=SGT)
        # Non-holiday SGT 14:00 (outside 20:00-10:00 window).
        self.blocked_now = datetime.datetime(2027, 1, 5, 14, 0, 0, tzinfo=SGT)

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def _base_cfg(self, **overrides: typing.Any) -> uq.Config:
        params: typing.Dict[str, typing.Any] = {
            "ios_devices": [UDID_A, UDID_B],
            "android_devices": [ANDROID_IP, ANDROID_USB],
            "deploy_denylist": [],
            "log_dir": str(self.log_dir),
            "holidays_file": str(self.root / "nonexistent-holidays.txt"),
            "keep_old_packages": 1,
        }
        params.update(overrides)
        return uq.Config(**params)

    def test_ipa_staging_metadata_extraction_and_sha256_mismatch(self) -> None:
        cfg = self._base_cfg()
        exp = datetime.datetime(2028, 3, 15, 12, 30, 0, tzinfo=UTC)
        ipa = make_synthetic_ipa(
            self.artifacts_dir / "app.ipa",
            bundle_id="com.example.mypeless.remote",
            version="2.0.1",
            build="108",
            expiration=exp,
            provisioned_devices=[UDID_A, UDID_B],
            team_id="TEAM987654",
        )

        # Wrong expected sha256 fails closed without modifying state dir.
        with self.assertRaises(ValueError):
            uq.stage_artifact(
                state_dir=self.state_dir,
                cfg=cfg,
                platform="ios",
                channel="release",
                file_path=ipa,
                expected_sha256="0" * 64,
            )
        self.assertFalse((self.state_dir / "current-ios.json").exists())

        actual_sha, _ = uq.compute_sha256(ipa)
        manifest = uq.stage_artifact(
            state_dir=self.state_dir,
            cfg=cfg,
            platform="ios",
            channel="release",
            file_path=ipa,
            expected_sha256=actual_sha.upper(),
            move=True,
            now_fn=lambda: self.allowed_now,
        )
        self.assertFalse(ipa.exists())
        self.assertEqual(manifest["bundle_id"], "com.example.mypeless.remote")
        self.assertEqual(manifest["version"], "2.0.1")
        self.assertEqual(manifest["build"], "108")
        self.assertEqual(manifest["team_id"], "TEAM987654")
        self.assertEqual(manifest["profile_expiration"], "2028-03-15T12:30:00Z")
        self.assertEqual(manifest["provisioned_devices"], [UDID_A, UDID_B])
        self.assertTrue((self.state_dir / "packages" / "ios" / manifest["filename"]).is_file())

    def test_channel_switching_release_dev_and_idempotency(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A], android_devices=[ANDROID_IP])
        ios_dev = make_devicectl_device(UDID_A, COREDEV_A, "Test-iPhone-A")
        runner = FakeCommandRunner(ios_devices=[ios_dev], android_online=[ANDROID_IP])
        which_adb = lambda name: "/opt/homebrew/bin/adb" if name == "adb" else None

        # 1. Stage release IPA + APK -> both install.
        rel_ipa = make_synthetic_ipa(self.artifacts_dir / "rel.ipa", version="1.0.0", build="10", payload_salt=b"rel1")
        rel_apk = self.artifacts_dir / "rel.apk"
        rel_apk.write_bytes(b"FAKE-APK-RELEASE-1")
        m_ios_rel = uq.stage_artifact(self.state_dir, cfg, "ios", "release", rel_ipa, now_fn=lambda: self.allowed_now)
        m_and_rel = uq.stage_artifact(
            self.state_dir, cfg, "android", "release", rel_apk, version="1.0.0", build="10", now_fn=lambda: self.allowed_now
        )

        res1 = uq.run_queue(
            self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner, which_fn=which_adb
        )
        self.assertEqual(res1["platforms"]["ios"]["devices"], [{"id": UDID_A, "name": "Test-iPhone-A", "action": "installed"}])
        self.assertEqual(res1["platforms"]["android"]["devices"], [{"id": ANDROID_IP, "action": "installed"}])
        # Verify adb used -r -d for seamless release/dev switching.
        adb_install_calls = [c for c in runner.calls if os.path.basename(c[0]) == "adb" and "install" in c]
        self.assertEqual(len(adb_install_calls), 1)
        self.assertIn("-r", adb_install_calls[0])
        self.assertIn("-d", adb_install_calls[0])

        # 2. Same sha256 on next tick -> skipped as up_to_date without install calls.
        runner.calls.clear()
        res2 = uq.run_queue(
            self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner, which_fn=which_adb
        )
        self.assertEqual(res2["platforms"]["ios"]["devices"][0]["action"], "up_to_date")
        self.assertEqual(res2["platforms"]["android"]["devices"][0]["action"], "up_to_date")
        self.assertFalse(any("install" in c for c in runner.calls))

        # 3. Stage newer dev IPA + APK -> overwrites current and installs.
        dev_ipa = make_synthetic_ipa(self.artifacts_dir / "dev.ipa", version="1.0.0-dev", build="11", payload_salt=b"dev2")
        dev_apk = self.artifacts_dir / "dev.apk"
        dev_apk.write_bytes(b"FAKE-APK-DEV-2")
        m_ios_dev = uq.stage_artifact(self.state_dir, cfg, "ios", "dev", dev_ipa, now_fn=lambda: self.allowed_now)
        m_and_dev = uq.stage_artifact(
            self.state_dir, cfg, "android", "dev", dev_apk, version="1.0.0-dev", build="11", now_fn=lambda: self.allowed_now
        )
        self.assertNotEqual(m_ios_rel["sha256"], m_ios_dev["sha256"])
        self.assertNotEqual(m_and_rel["sha256"], m_and_dev["sha256"])

        res3 = uq.run_queue(
            self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner, which_fn=which_adb
        )
        self.assertEqual(res3["platforms"]["ios"]["devices"][0]["action"], "installed")
        self.assertEqual(res3["platforms"]["android"]["devices"][0]["action"], "installed")

        # 4. Stage newer release IPA + APK -> switches back from dev to release.
        rel2_ipa = make_synthetic_ipa(self.artifacts_dir / "rel2.ipa", version="1.1.0", build="12", payload_salt=b"rel3")
        rel2_apk = self.artifacts_dir / "rel2.apk"
        rel2_apk.write_bytes(b"FAKE-APK-RELEASE-3")
        uq.stage_artifact(self.state_dir, cfg, "ios", "release", rel2_ipa, now_fn=lambda: self.allowed_now)
        uq.stage_artifact(
            self.state_dir, cfg, "android", "release", rel2_apk, version="1.1.0", build="12", now_fn=lambda: self.allowed_now
        )
        res4 = uq.run_queue(
            self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner, which_fn=which_adb
        )
        self.assertEqual(res4["platforms"]["ios"]["devices"][0]["action"], "installed")
        self.assertEqual(res4["platforms"]["android"]["devices"][0]["action"], "installed")

    def test_allowlist_denylist_and_non_ios_filtering(self) -> None:
        cfg = self._base_cfg(
            ios_devices=[UDID_A, UDID_B, UDID_DENIED, UDID_WATCH],
            android_devices=[ANDROID_IP, ANDROID_DENIED],
            deploy_denylist=["*Personal*", UDID_DENIED, "192.0.2.99:*"],
        )
        ipa = make_synthetic_ipa(
            self.artifacts_dir / "filter.ipa",
            provisioned_devices=[UDID_A, UDID_B, UDID_DENIED, UDID_UNALLOWED, UDID_WATCH],
        )
        apk = self.artifacts_dir / "filter.apk"
        apk.write_bytes(b"FAKE-APK")
        uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa)
        uq.stage_artifact(self.state_dir, cfg, "android", "release", apk)

        runner = FakeCommandRunner(
            ios_devices=[
                make_devicectl_device(UDID_A, COREDEV_A, "Lab-Phone-A"),
                # Allowlisted by UDID, but name matches *Personal* denylist glob!
                make_devicectl_device(UDID_B, COREDEV_B, "User-Personal-iPhone"),
                # Allowlisted by UDID, also explicitly in denylist!
                make_devicectl_device(UDID_DENIED, COREDEV_DENIED, "Denied-Phone"),
                # Paired iOS device NOT in allowlist!
                make_devicectl_device(UDID_UNALLOWED, COREDEV_UNALLOWED, "Unknown-Phone"),
                # Paired watchOS device even though its UDID is in allowlist!
                make_devicectl_device(UDID_WATCH, COREDEV_WATCH, "Lab-Watch", platform="watchOS"),
                # Unpaired iOS device
                make_devicectl_device("00000000-0000000000005555", "11111111-2222-3333-4444-000000005555", "Unpaired", pairing_state="unpaired"),
            ],
            android_online=[ANDROID_IP, ANDROID_DENIED, ANDROID_UNALLOWED],
        )
        which_adb = lambda name: "/opt/homebrew/bin/adb" if name == "adb" else None

        res = uq.run_queue(
            self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner, which_fn=which_adb
        )
        self.assertEqual([d["id"] for d in res["platforms"]["ios"]["devices"]], [UDID_A])
        self.assertEqual([d["id"] for d in res["platforms"]["android"]["devices"]], [ANDROID_IP])
        # Ensure denied Android IP was not even passed to adb connect.
        adb_connects = [c for c in runner.calls if os.path.basename(c[0]) == "adb" and c[1] == "connect"]
        self.assertEqual(adb_connects, [["/opt/homebrew/bin/adb", "connect", ANDROID_IP]])

    def test_profile_expired_and_udid_not_provisioned_skip_without_retries(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A, UDID_B])
        runner = FakeCommandRunner(
            ios_devices=[
                make_devicectl_device(UDID_A, COREDEV_A, "Phone-A"),
                make_devicectl_device(UDID_B, COREDEV_B, "Phone-B"),
            ]
        )

        # Case 1: Expired provisioning profile -> neither device probed or installed.
        expired_ipa = make_synthetic_ipa(
            self.artifacts_dir / "expired.ipa",
            expiration=datetime.datetime(2026, 12, 31, 0, 0, 0, tzinfo=UTC),
            provisioned_devices=[UDID_A, UDID_B],
            payload_salt=b"expired",
        )
        uq.stage_artifact(self.state_dir, cfg, "ios", "dev", expired_ipa, now_fn=lambda: self.allowed_now)
        res1 = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(
            {d["id"]: d["action"] for d in res1["platforms"]["ios"]["devices"]},
            {UDID_A: "profile_expired", UDID_B: "profile_expired"},
        )
        self.assertFalse(any("info" in c or "install" in c for c in runner.calls))

        # Case 2: Valid profile containing ONLY UDID_A -> UDID_A installs, UDID_B gets udid_not_provisioned.
        runner.calls.clear()
        partial_ipa = make_synthetic_ipa(
            self.artifacts_dir / "partial.ipa",
            expiration=datetime.datetime(2028, 1, 1, 0, 0, 0, tzinfo=UTC),
            provisioned_devices=[UDID_A],
            payload_salt=b"partial",
        )
        uq.stage_artifact(self.state_dir, cfg, "ios", "dev", partial_ipa, now_fn=lambda: self.allowed_now)
        res2 = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(
            {d["id"]: d["action"] for d in res2["platforms"]["ios"]["devices"]},
            {UDID_A: "installed", UDID_B: "udid_not_provisioned"},
        )
        # Next tick still skips UDID_B with zero probe/install calls.
        runner.calls.clear()
        res3 = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(
            {d["id"]: d["action"] for d in res3["platforms"]["ios"]["devices"]},
            {UDID_A: "up_to_date", UDID_B: "udid_not_provisioned"},
        )
        self.assertFalse(any("info" in c or "install" in c for c in runner.calls))

    def test_offline_probe_retries_immediately_and_install_failure_backs_off(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A])
        ios_dev = make_devicectl_device(UDID_A, COREDEV_A, "Phone-A")

        # Install v1 first so installed_sha256 is populated.
        ipa1 = make_synthetic_ipa(self.artifacts_dir / "v1.ipa", version="1.0", build="1", payload_salt=b"v1")
        m1 = uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa1, now_fn=lambda: self.allowed_now)
        runner = FakeCommandRunner(ios_devices=[ios_dev])
        uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)

        # Stage v2; device is offline during probe.
        ipa2 = make_synthetic_ipa(self.artifacts_dir / "v2.ipa", version="2.0", build="2", payload_salt=b"v2")
        uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa2, now_fn=lambda: self.allowed_now)

        runner.ios_probe_rc[COREDEV_A] = 1
        res_off = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(res_off["platforms"]["ios"]["devices"][0]["action"], "offline")
        st = uq.load_state(self.state_dir)["devices"]["ios"][UDID_A]
        self.assertEqual(st["installed_sha256"], m1["sha256"])
        self.assertIsNone(st.get("next_retry_after"))

        # 5 minutes later device comes online, but install fails -> 15 min backoff.
        t_plus_5 = self.allowed_now + datetime.timedelta(minutes=5)
        runner.ios_probe_rc[COREDEV_A] = 0
        runner.ios_install_rc[COREDEV_A] = 1
        res_fail = uq.run_queue(self.state_dir, cfg, now_fn=lambda: t_plus_5, run_cmd=runner)
        self.assertEqual(res_fail["platforms"]["ios"]["devices"][0]["action"], "install_failed")
        st = uq.load_state(self.state_dir)["devices"]["ios"][UDID_A]
        self.assertEqual(st["consecutive_failures"], 1)
        self.assertEqual(st["installed_sha256"], m1["sha256"])

        # 10 minutes after failure -> still in backoff (zero install attempts).
        runner.calls.clear()
        t_plus_15 = t_plus_5 + datetime.timedelta(minutes=10)
        res_backoff = uq.run_queue(self.state_dir, cfg, now_fn=lambda: t_plus_15, run_cmd=runner)
        self.assertEqual(res_backoff["platforms"]["ios"]["devices"][0]["action"], "backoff")
        self.assertFalse(any("install" in c for c in runner.calls))

        # Staging a brand-new v3 immediately resets backoff and installs right away!
        ipa3 = make_synthetic_ipa(self.artifacts_dir / "v3.ipa", version="3.0", build="3", payload_salt=b"v3")
        m3 = uq.stage_artifact(self.state_dir, cfg, "ios", "dev", ipa3, now_fn=lambda: t_plus_15)
        runner.ios_install_rc[COREDEV_A] = 0
        res_v3 = uq.run_queue(self.state_dir, cfg, now_fn=lambda: t_plus_15, run_cmd=runner)
        self.assertEqual(res_v3["platforms"]["ios"]["devices"][0]["action"], "installed")
        st = uq.load_state(self.state_dir)["devices"]["ios"][UDID_A]
        self.assertEqual(st["installed_sha256"], m3["sha256"])
        self.assertEqual(st["consecutive_failures"], 0)
        self.assertIsNone(st["next_retry_after"])

    def test_install_success_with_launch_failure_persists_installed_sha(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A], launch_ios_after_install=True)
        ios_dev = make_devicectl_device(UDID_A, COREDEV_A, "Locked-Phone")
        ipa = make_synthetic_ipa(self.artifacts_dir / "launch.ipa", payload_salt=b"launch")
        m = uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa, now_fn=lambda: self.allowed_now)

        runner = FakeCommandRunner(ios_devices=[ios_dev], ios_install_rc={COREDEV_A: 0}, ios_launch_rc={COREDEV_A: 1})
        res1 = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(res1["platforms"]["ios"]["devices"][0]["action"], "installed_launch_deferred")

        st = uq.load_state(self.state_dir)["devices"]["ios"][UDID_A]
        self.assertEqual(st["installed_sha256"], m["sha256"])
        self.assertEqual(st["last_result"], "installed_launch_deferred")
        self.assertIn("locked", st["last_error"].lower())

        # Subsequent tick sees up_to_date — NO reinstall loop!
        runner.calls.clear()
        res2 = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(res2["platforms"]["ios"]["devices"][0]["action"], "up_to_date")
        self.assertFalse(any("install" in c for c in runner.calls))

    def test_corrupted_artifact_fails_closed(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A])
        ipa = make_synthetic_ipa(self.artifacts_dir / "corrupt.ipa", payload_salt=b"good")
        m = uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa, now_fn=lambda: self.allowed_now)

        # Tamper with staged file on disk.
        staged_file = self.state_dir / "packages" / "ios" / m["filename"]
        staged_file.write_bytes(staged_file.read_bytes() + b"TAMPERED")

        runner = FakeCommandRunner(ios_devices=[make_devicectl_device(UDID_A, COREDEV_A, "Phone-A")])
        res = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.allowed_now, run_cmd=runner)
        self.assertEqual(res["platforms"]["ios"]["status"], "artifact_corrupt")
        # Never even called devicectl!
        self.assertEqual(runner.calls, [])

    def test_outside_window_skips_fast_without_device_commands(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A])
        ipa = make_synthetic_ipa(self.artifacts_dir / "win.ipa")
        uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa)
        runner = FakeCommandRunner(ios_devices=[make_devicectl_device(UDID_A, COREDEV_A, "Phone-A")])

        res = uq.run_queue(self.state_dir, cfg, now_fn=lambda: self.blocked_now, run_cmd=runner)
        self.assertEqual(res["status"], "skipped_outside_window")
        self.assertEqual(runner.calls, [])

        # With force=True, bypasses schedule gate.
        res_forced = uq.run_queue(self.state_dir, cfg, force=True, now_fn=lambda: self.blocked_now, run_cmd=runner)
        self.assertEqual(res_forced["platforms"]["ios"]["devices"][0]["action"], "installed")

    def test_package_gc_and_flock_contention(self) -> None:
        cfg = self._base_cfg(keep_old_packages=1)
        pkg_dir = self.state_dir / "packages" / "android"
        manifests = []
        for idx in range(4):
            apk = self.artifacts_dir / f"app-{idx}.apk"
            apk.write_bytes(f"APK-BODY-{idx}".encode("utf-8"))
            m = uq.stage_artifact(self.state_dir, cfg, "android", "dev", apk, version="1.0", build=str(idx))
            # Assign deterministic increasing mtimes so GC ordering is unambiguous.
            staged = pkg_dir / m["filename"]
            ts = 1_800_000_000 + idx * 10
            os.utime(staged, (ts, ts))
            manifests.append(m)

        # Active (idx=3) + KEEP_OLD_PACKAGES=1 newest older (idx=2) => 2 files kept.
        remaining = sorted(p.name for p in pkg_dir.iterdir() if p.is_file())
        self.assertEqual(remaining, sorted([manifests[2]["filename"], manifests[3]["filename"]]))

        # Single-instance flock contention: hold queue.lock from another file descriptor.
        lock_path = self.state_dir / "queue.lock"
        with open(lock_path, "a+", encoding="utf-8") as held:
            fcntl.flock(held.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            try:
                runner = FakeCommandRunner()
                res = uq.run_queue(self.state_dir, cfg, force=True, now_fn=lambda: self.allowed_now, run_cmd=runner)
                self.assertEqual(res["status"], "already_running")
                self.assertEqual(runner.calls, [])
            finally:
                fcntl.flock(held.fileno(), fcntl.LOCK_UN)

    def test_status_report_and_launch_agent_plist(self) -> None:
        cfg = self._base_cfg(ios_devices=[UDID_A, UDID_B])
        ipa = make_synthetic_ipa(self.artifacts_dir / "stat.ipa", version="3.1.0", build="77")
        uq.stage_artifact(self.state_dir, cfg, "ios", "release", ipa, now_fn=lambda: self.allowed_now)

        report = uq.build_status_report(self.state_dir, cfg, now_fn=lambda: self.allowed_now)
        self.assertTrue(report["schedule"]["allowed"])
        self.assertEqual(report["staged"]["ios"]["version"], "3.1.0")
        self.assertEqual(report["staged"]["ios"]["provisioned_device_count"], 2)
        human = uq.format_status_human(report)
        self.assertIn("ALLOWED", human)
        self.assertIn("v3.1.0 (77)", human)
        self.assertIn(UDID_A, human)

        plist = uq.build_launch_agent_plist(QUEUE_SCRIPT, self.log_dir, interval=900)
        self.assertEqual(plist["Label"], "com.ybbapp.mypeless.offline-updater")
        self.assertEqual(plist["StartInterval"], 900)
        self.assertFalse(plist["RunAtLoad"])
        self.assertEqual(plist["Nice"], 5)
        self.assertEqual(plist["ProcessType"], "Background")
        self.assertEqual(plist["ProgramArguments"][0], "/usr/bin/python3")
        self.assertEqual(plist["ProgramArguments"][-1], "run")

    def test_config_parsing_and_macos_self_update(self) -> None:
        env_file = self.root / "offline-updater.env"
        env_file.write_text(
            "\n".join(
                [
                    "# Sample config",
                    f'IOS_DEVICES="{UDID_A}, {UDID_B}"',
                    f"ANDROID_DEVICES='{ANDROID_IP}'",
                    "DEPLOY_DENYLIST=*personal* # inline comment",
                    "ENABLE_MACOS_SELF_UPDATE=true",
                    "WINDOW_START_HOUR=21",
                    "WINDOW_END_HOUR=9",
                    "SKIP_WEEKENDS=true",
                    "KEEP_OLD_PACKAGES=2",
                ]
            )
            + "\n",
            encoding="utf-8",
        )
        cfg = uq.load_config(str(env_file))
        self.assertEqual(cfg.ios_devices, [UDID_A, UDID_B])
        self.assertEqual(cfg.android_devices, [ANDROID_IP])
        self.assertEqual(cfg.deploy_denylist, ["*personal*"])
        self.assertTrue(cfg.enable_macos_self_update)
        self.assertEqual(cfg.window_start_hour, 21)
        self.assertEqual(cfg.window_end_hour, 9)
        self.assertTrue(cfg.skip_weekends)
        self.assertEqual(cfg.keep_old_packages, 2)

        # Exercise macOS self-update flow against a sandboxed Applications dir.
        apps_dir = self.root / "Applications"
        apps_dir.mkdir(parents=True, exist_ok=True)
        old_app = apps_dir / "Mypeless.app"
        old_app.mkdir()
        (old_app / "marker.txt").write_text("old", encoding="utf-8")

        mac_zip = self.artifacts_dir / "Mypeless-1.2.3.zip"
        mac_zip.write_bytes(b"FAKE-MACOS-ZIP")
        mac_cfg = self._base_cfg(enable_macos_self_update=True, launch_macos_after_install=True)
        m = uq.stage_artifact(self.state_dir, mac_cfg, "macos", "release", mac_zip, version="1.2.3", build="50")

        calls: typing.List[typing.List[str]] = []

        def fake_macos_runner(cmd: typing.Sequence[str], timeout: int) -> uq.CmdResult:
            cl = list(cmd)
            calls.append(cl)
            if cl[:2] == ["ditto", "-xk"]:
                out_dir = pathlib.Path(cl[3])
                app_dir = out_dir / "Mypeless.app"
                app_dir.mkdir(parents=True, exist_ok=True)
                (app_dir / "marker.txt").write_text("new", encoding="utf-8")
                return uq.CmdResult(returncode=0)
            if cl[0] == "ditto" and len(cl) == 3:
                src_dir, dst_dir = pathlib.Path(cl[1]), pathlib.Path(cl[2])
                dst_dir.mkdir(parents=True, exist_ok=True)
                (dst_dir / "marker.txt").write_text((src_dir / "marker.txt").read_text(encoding="utf-8"), encoding="utf-8")
                return uq.CmdResult(returncode=0)
            return uq.CmdResult(returncode=0)

        res = uq.run_queue(
            self.state_dir,
            mac_cfg,
            platform="macos",
            now_fn=lambda: self.allowed_now,
            run_cmd=fake_macos_runner,
            applications_dir=apps_dir,
        )
        self.assertEqual(res["platforms"]["macos"]["devices"], [{"id": "local-macos", "action": "installed"}])
        self.assertEqual((apps_dir / "Mypeless.app" / "marker.txt").read_text(encoding="utf-8"), "new")
        self.assertEqual(uq.load_state(self.state_dir)["devices"]["macos"]["local-macos"]["installed_sha256"], m["sha256"])
        self.assertTrue(any(c[:4] == ["codesign", "--verify", "--deep", "--strict"] for c in calls))
        self.assertTrue(any(c[:2] == ["open", "-a"] for c in calls))


class PushScriptTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)
        self.bin_dir = self.root / "bin"
        self.remote_home = self.root / "remote-home"
        self.remote_tmp = self.root / "remote-tmp"
        self.artifacts_dir = self.root / "artifacts"
        self.hc_log = self.root / "mock-hc.jsonl"
        self.ssh_log = self.root / "mock-ssh.jsonl"
        self.rsync_log = self.root / "mock-rsync.jsonl"
        self.launchctl_log = self.root / "mock-launchctl.jsonl"
        for d in (self.bin_dir, self.remote_home, self.remote_tmp, self.artifacts_dir):
            d.mkdir(parents=True, exist_ok=True)
        self._install_mock_tools()

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def _clear_logs(self) -> None:
        for p in (self.hc_log, self.ssh_log, self.rsync_log, self.launchctl_log):
            if p.exists():
                p.unlink()

    def _install_mock_tools(self) -> None:
        mock_hc = self.bin_dir / "hc"
        mock_hc.write_text(
            """#!/usr/bin/env python3
import json
import os
import subprocess
import sys

def main():
    args = sys.argv[1:]
    log_path = os.environ["MOCK_HC_LOG"]
    if not args or args[0] != "exec":
        sys.stderr.write(f"mock-hc: unsupported subcommand: {args!r}\\n")
        return 2

    i = 1
    has_stdin = False
    target_host = None
    while i < len(args):
        tok = args[i]
        if tok == "--":
            i += 1
            break
        if tok in ("-i", "--stdin"):
            has_stdin = True
            i += 1
        elif tok in ("--on", "--cwd", "--env", "--timeout"):
            if tok == "--on" and i + 1 < len(args):
                target_host = args[i + 1]
            i += 2
        elif tok == "--json":
            i += 1
        else:
            break
    cmd = args[i:]
    if not cmd:
        sys.stderr.write("mock-hc: missing command argv\\n")
        return 2

    raw_stdin = b"" if sys.stdin.isatty() else sys.stdin.buffer.read()
    entry = {
        "subcommand": "exec",
        "host": target_host,
        "has_stdin": has_stdin,
        "stdin_len": len(raw_stdin),
        "cmd": cmd,
    }
    with open(log_path, "a", encoding="utf-8") as fh:
        fh.write(json.dumps(entry) + "\\n")

    # Enforce real hc exec semantics: fail loudly if piped stdin is supplied without -i/--stdin.
    if raw_stdin and not has_stdin:
        sys.stderr.write("mock-hc error: hc exec invoked with piped stdin without -i/--stdin\\n")
        return 99

    max_stdin_raw = os.environ.get("MOCK_HC_MAX_STDIN_BYTES", "").strip()
    if has_stdin and max_stdin_raw:
        max_stdin = int(max_stdin_raw)
        if len(raw_stdin) > max_stdin:
            sys.stderr.write(f"error: at most {max_stdin} bytes piped in (got {len(raw_stdin)})\\n")
            return 6

    forwarded = raw_stdin if has_stdin else b""
    fault = os.environ.get("MOCK_HC_FAULT", "").strip()
    if has_stdin and forwarded and fault:
        if fault == "drop_stdin":
            forwarded = b""
        elif fault == "truncate_stdin":
            forwarded = forwarded[: max(1, len(forwarded) // 2)]
        elif fault == "corrupt_stdin":
            ba = bytearray(forwarded)
            ba[len(ba) // 2] ^= 0xFF
            forwarded = bytes(ba)

    remote_env = dict(os.environ)
    remote_env["HOME"] = os.environ["MOCK_REMOTE_HOME"]
    remote_env["TMPDIR"] = os.environ["MOCK_REMOTE_TMPDIR"]
    proc = subprocess.run(cmd, input=forwarded, env=remote_env, check=False)
    return proc.returncode

if __name__ == "__main__":
    sys.exit(main())
""",
            encoding="utf-8",
        )
        mock_hc.chmod(mock_hc.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

        mock_ssh = self.bin_dir / "ssh"
        mock_ssh.write_text(
            """#!/usr/bin/env python3
import json
import os
import subprocess
import sys

def main():
    args = sys.argv[1:]
    log_path = os.environ["MOCK_SSH_LOG"]
    i = 0
    while i < len(args) and args[i].startswith("-"):
        tok = args[i]
        if tok == "--":
            i += 1
            break
        if tok in ("-o", "-p", "-i", "-l", "-F"):
            i += 2
        else:
            i += 1
    if i >= len(args):
        sys.stderr.write("mock-ssh: missing host\\n")
        return 2
    target_host = args[i]
    remote_cmd = " ".join(args[i + 1 :])
    raw_stdin = b"" if sys.stdin.isatty() else sys.stdin.buffer.read()

    with open(log_path, "a", encoding="utf-8") as fh:
        fh.write(
            json.dumps(
                {
                    "host": target_host,
                    "remote_cmd": remote_cmd,
                    "stdin_len": len(raw_stdin),
                }
            )
            + "\\n"
        )

    forwarded = raw_stdin
    fault = os.environ.get("MOCK_SSH_FAULT", "").strip()
    if forwarded and fault:
        if fault == "drop_stdin":
            forwarded = b""
        elif fault == "truncate_stdin":
            forwarded = forwarded[: max(1, len(forwarded) // 2)]
        elif fault == "corrupt_stdin":
            ba = bytearray(forwarded)
            ba[len(ba) // 2] ^= 0xFF
            forwarded = bytes(ba)

    remote_env = dict(os.environ)
    remote_env["HOME"] = os.environ["MOCK_REMOTE_HOME"]
    remote_env["TMPDIR"] = os.environ["MOCK_REMOTE_TMPDIR"]
    proc = subprocess.run(["/bin/sh", "-c", remote_cmd], input=forwarded, env=remote_env, check=False)
    return proc.returncode

if __name__ == "__main__":
    sys.exit(main())
""",
            encoding="utf-8",
        )
        mock_ssh.chmod(mock_ssh.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

        mock_rsync = self.bin_dir / "rsync"
        mock_rsync.write_text(
            """#!/usr/bin/env python3
import json
import os
import pathlib
import sys

def main():
    args = sys.argv[1:]
    log_path = os.environ["MOCK_RSYNC_LOG"]
    flags = []
    rsh = None
    positional = []
    i = 0
    end_opts = False
    while i < len(args):
        tok = args[i]
        if not end_opts and tok == "--":
            end_opts = True
            i += 1
            continue
        if not end_opts and tok == "-e" and i + 1 < len(args):
            rsh = args[i + 1]
            i += 2
            continue
        if not end_opts and tok.startswith("-"):
            flags.append(tok)
            i += 1
            continue
        positional.append(tok)
        i += 1

    if len(positional) != 2:
        sys.stderr.write(f"mock-rsync: expected src and dst, got {positional!r}\\n")
        return 2
    src, dst = positional
    if ":" not in dst:
        sys.stderr.write(f"mock-rsync: expected host:path dst, got {dst!r}\\n")
        return 2
    dst_host, dst_path = dst.split(":", 1)

    with open(log_path, "a", encoding="utf-8") as fh:
        fh.write(
            json.dumps(
                {
                    "argv": args,
                    "flags": flags,
                    "rsh": rsh,
                    "src": src,
                    "dst_host": dst_host,
                    "dst_path": dst_path,
                }
            )
            + "\\n"
        )

    fail_code = os.environ.get("MOCK_RSYNC_FAIL", "").strip()
    if fail_code:
        if os.environ.get("MOCK_RSYNC_PARTIAL_BEFORE_FAIL", "").strip():
            pathlib.Path(dst_path).parent.mkdir(parents=True, exist_ok=True)
            pathlib.Path(dst_path).write_bytes(b"PARTIAL-JUNK-BEFORE-RSYNC-FAILURE")
        sys.stderr.write("mock-rsync: ssh connection failed\\n")
        return int(fail_code) if fail_code.isdigit() else 255

    data = pathlib.Path(src).read_bytes()
    fault = os.environ.get("MOCK_RSYNC_FAULT", "").strip()
    if fault == "drop":
        data = b""
    elif fault == "truncate":
        data = data[: max(1, len(data) // 2)]
    elif fault == "corrupt" and data:
        ba = bytearray(data)
        ba[len(ba) // 2] ^= 0xFF
        data = bytes(ba)

    dst_file = pathlib.Path(dst_path)
    dst_file.parent.mkdir(parents=True, exist_ok=True)
    dst_file.write_bytes(data)
    return 0

if __name__ == "__main__":
    sys.exit(main())
""",
            encoding="utf-8",
        )
        mock_rsync.chmod(mock_rsync.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

        mock_launchctl = self.bin_dir / "launchctl"
        mock_launchctl.write_text(
            """#!/usr/bin/env python3
import json
import os
import sys

with open(os.environ["MOCK_LAUNCHCTL_LOG"], "a", encoding="utf-8") as fh:
    fh.write(json.dumps(sys.argv[1:]) + "\\n")
sys.exit(0)
""",
            encoding="utf-8",
        )
        mock_launchctl.chmod(mock_launchctl.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

    def _build_path_without_rsync(self) -> str:
        no_rsync_dir = self.root / "bin-no-rsync"
        no_rsync_dir.mkdir(parents=True, exist_ok=True)
        for src_dir in (self.bin_dir, pathlib.Path("/bin"), pathlib.Path("/usr/bin")):
            if not src_dir.is_dir():
                continue
            for entry in src_dir.iterdir():
                if entry.name == "rsync":
                    continue
                link_path = no_rsync_dir / entry.name
                if not link_path.exists():
                    try:
                        link_path.symlink_to(entry)
                    except OSError:
                        pass
        return str(no_rsync_dir)

    def _run_push(
        self,
        args: typing.Sequence[str],
        fault: str = "",
        extra_env: typing.Optional[typing.Dict[str, str]] = None,
    ) -> subprocess.CompletedProcess:
        env = dict(os.environ)
        env["PATH"] = f"{self.bin_dir}:{env.get('PATH', '/usr/bin:/bin')}"
        env["MOCK_HC_LOG"] = str(self.hc_log)
        env["MOCK_SSH_LOG"] = str(self.ssh_log)
        env["MOCK_RSYNC_LOG"] = str(self.rsync_log)
        env["MOCK_LAUNCHCTL_LOG"] = str(self.launchctl_log)
        env["MOCK_REMOTE_HOME"] = str(self.remote_home)
        env["MOCK_REMOTE_TMPDIR"] = str(self.remote_tmp)
        env["MOCK_HC_FAULT"] = fault
        env.pop("MOCK_HC_MAX_STDIN_BYTES", None)
        env.pop("MOCK_RSYNC_FAIL", None)
        env.pop("MOCK_RSYNC_FAULT", None)
        env.pop("MOCK_RSYNC_PARTIAL_BEFORE_FAIL", None)
        env.pop("MOCK_SSH_FAULT", None)
        env.pop("HC_CHUNK_BYTES", None)
        if extra_env:
            env.update(extra_env)
        return subprocess.run(
            [str(PUSH_SCRIPT), *args],
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            env=env,
            check=False,
        )

    def _read_jsonl(self, path: pathlib.Path) -> typing.List[typing.Dict[str, typing.Any]]:
        if not path.exists():
            return []
        return [
            json.loads(line)
            for line in path.read_text(encoding="utf-8").splitlines()
            if line.strip()
        ]

    def _read_hc_calls(self) -> typing.List[typing.Dict[str, typing.Any]]:
        return self._read_jsonl(self.hc_log)

    def _read_ssh_calls(self) -> typing.List[typing.Dict[str, typing.Any]]:
        return self._read_jsonl(self.ssh_log)

    def _read_rsync_calls(self) -> typing.List[typing.Dict[str, typing.Any]]:
        return self._read_jsonl(self.rsync_log)

    def test_push_script_bash_syntax_and_help(self) -> None:
        syntax = subprocess.run(["bash", "-n", str(PUSH_SCRIPT)], capture_output=True, text=True, check=False)
        self.assertEqual(syntax.returncode, 0, msg=syntax.stderr)

        help_res = subprocess.run([str(PUSH_SCRIPT), "--help"], capture_output=True, text=True, check=False)
        self.assertEqual(help_res.returncode, 0, msg=help_res.stderr)
        for token in ("--host", "--transport", "--file-transfer", "--rsync-host", "--channel", "--setup", "rsync -rzvP"):
            self.assertIn(token, help_res.stdout)

        bad_transport = self._run_push(["--host", "mock-mgmt", "--transport", "ftp", "--status"])
        self.assertEqual(bad_transport.returncode, 2)
        bad_transfer = self._run_push(["--host", "mock-mgmt", "--file-transfer", "ftp", "--status"])
        self.assertEqual(bad_transfer.returncode, 2)
        bad_chunk = self._run_push(
            ["--host", "mock-mgmt", "--status"],
            extra_env={"HC_CHUNK_BYTES": "0"},
        )
        self.assertEqual(bad_chunk.returncode, 2)

    def test_push_default_rsync_setup_and_ipa_end_to_end(self) -> None:
        ipa = make_synthetic_ipa(
            self.artifacts_dir / "synthetic.ipa",
            bundle_id="com.example.mypeless.remote",
            version="2.4.0",
            build="91",
            payload_salt=bytes(range(256)) * 8,
        )
        local_script_sha, local_script_size = uq.compute_sha256(QUEUE_SCRIPT)
        local_ipa_sha, local_ipa_size = uq.compute_sha256(ipa)
        example_env = SCRIPT_DIR / "offline-updater.env.example"
        local_env_sha, local_env_size = uq.compute_sha256(example_env)

        # Default transport (omitted) must be rsync (-rzvP) + ssh for remote commands.
        res = self._run_push(["--host", "mock-mgmt", "--setup", "--ipa", str(ipa)])
        self.assertEqual(res.returncode, 0, msg=f"stdout:\n{res.stdout}\nstderr:\n{res.stderr}")

        rsync_calls = self._read_rsync_calls()
        ssh_calls = self._read_ssh_calls()
        hc_calls = self._read_hc_calls()
        self.assertEqual(len(rsync_calls), 3)
        self.assertGreaterEqual(len(ssh_calls), 6)
        self.assertEqual(hc_calls, [])
        for call in rsync_calls:
            self.assertIn("-rzvP", call["flags"])
            self.assertEqual(call["dst_host"], "mock-mgmt")
            self.assertIsNone(call["rsh"])
        for call in ssh_calls:
            self.assertEqual(call["host"], "mock-mgmt")

        # Verify remote queue script landed with exact bytes, SHA-256, and executable bit.
        remote_script = self.remote_home / ".local" / "bin" / "mypeless-update-queue.py"
        self.assertTrue(remote_script.is_file())
        self.assertTrue(os.access(remote_script, os.X_OK))
        remote_script_sha, remote_script_size = uq.compute_sha256(remote_script)
        self.assertEqual(remote_script_size, local_script_size)
        self.assertEqual(remote_script_sha, local_script_sha)

        # Verify example env file landed with exact bytes & SHA-256.
        remote_env = self.remote_home / ".config" / "mypeless" / "offline-updater.env.example"
        self.assertTrue(remote_env.is_file())
        remote_env_sha, remote_env_size = uq.compute_sha256(remote_env)
        self.assertEqual(remote_env_size, local_env_size)
        self.assertEqual(remote_env_sha, local_env_sha)

        # Verify LaunchAgent plist written and mock launchctl called.
        plist_path = self.remote_home / "Library" / "LaunchAgents" / f"{uq.LAUNCH_AGENT_LABEL}.plist"
        self.assertTrue(plist_path.is_file())
        self.assertTrue(self.launchctl_log.is_file())
        self.assertIn("bootstrap", self.launchctl_log.read_text(encoding="utf-8"))

        # Verify staged IPA manifest and exact binary payload + SHA-256.
        state_dir = self.remote_home / "Library" / "Application Support" / "MypelessUpdater"
        manifest = uq.load_current_manifest(state_dir, "ios")
        self.assertIsNotNone(manifest)
        assert manifest is not None
        self.assertEqual(manifest["sha256"], local_ipa_sha)
        self.assertEqual(manifest["size"], local_ipa_size)
        self.assertEqual(manifest["version"], "2.4.0")
        self.assertEqual(manifest["build"], "91")
        self.assertEqual(manifest["bundle_id"], "com.example.mypeless.remote")

        staged_ipa = state_dir / "packages" / "ios" / manifest["filename"]
        self.assertTrue(staged_ipa.is_file())
        staged_sha, staged_size = uq.compute_sha256(staged_ipa)
        self.assertEqual(staged_size, local_ipa_size)
        self.assertEqual(staged_sha, local_ipa_sha)
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

        # Verify --rsync-host overrides destination host for rsync only.
        self._clear_logs()
        res_alias = self._run_push(
            ["--host", "mock-mgmt", "--rsync-host", "alt-rsync-host", "--sync-script"]
        )
        self.assertEqual(res_alias.returncode, 0, msg=res_alias.stderr)
        self.assertEqual([c["dst_host"] for c in self._read_rsync_calls()], ["alt-rsync-host"])
        self.assertTrue(all(c["host"] == "mock-mgmt" for c in self._read_ssh_calls()))

    def test_push_hc_prefers_rsync_by_default(self) -> None:
        ipa = make_synthetic_ipa(
            self.artifacts_dir / "hc-rsync.ipa",
            bundle_id="com.example.mypeless.remote",
            version="2.6.0",
            build="95",
            payload_salt=bytes(range(256)) * 12,
        )
        local_ipa_sha, local_ipa_size = uq.compute_sha256(ipa)

        res = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--setup", "--ipa", str(ipa)]
        )
        self.assertEqual(res.returncode, 0, msg=f"stdout:\n{res.stdout}\nstderr:\n{res.stderr}")

        rsync_calls = self._read_rsync_calls()
        hc_calls = self._read_hc_calls()
        self.assertEqual(len(rsync_calls), 3)
        self.assertEqual(self._read_ssh_calls(), [])
        for call in rsync_calls:
            self.assertIn("-rzvP", call["flags"])
            self.assertEqual(call["rsh"], "ssh -o BatchMode=yes -o ConnectTimeout=5")
            self.assertEqual(call["dst_host"], "mock-mgmt")
        # Remote control commands ran via hc without piping file payloads over stdin.
        self.assertGreaterEqual(len(hc_calls), 6)
        self.assertTrue(all(c["host"] == "mock-mgmt" and not c["has_stdin"] for c in hc_calls))

        state_dir = self.remote_home / "Library" / "Application Support" / "MypelessUpdater"
        manifest = uq.load_current_manifest(state_dir, "ios")
        self.assertIsNotNone(manifest)
        assert manifest is not None
        self.assertEqual(manifest["sha256"], local_ipa_sha)
        self.assertEqual(manifest["size"], local_ipa_size)
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

    def test_push_hc_chunked_transfer_and_rsync_fallback(self) -> None:
        # Build a non-multiple-of-4096 incompressible IPA (>20 KiB) so it spans multiple 4096-byte chunks.
        ipa = make_synthetic_ipa(
            self.artifacts_dir / "chunked.ipa",
            bundle_id="com.example.mypeless.remote",
            version="2.7.0",
            build="101",
            payload_salt=random.Random(101).randbytes(22_345),
        )
        local_ipa_sha, local_ipa_size = uq.compute_sha256(ipa)
        self.assertGreater(local_ipa_size, 4096 * 4)

        # 1. Explicit --file-transfer hc: skips rsync, splits into <=4096-byte hc exec -i chunks
        #    while enforcing MOCK_HC_MAX_STDIN_BYTES=8192 (simulating hc's 8 MB stdin cap).
        res_explicit = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--setup", "--ipa", str(ipa)],
            extra_env={"HC_CHUNK_BYTES": "4096", "MOCK_HC_MAX_STDIN_BYTES": "8192"},
        )
        self.assertEqual(
            res_explicit.returncode, 0, msg=f"stdout:\n{res_explicit.stdout}\nstderr:\n{res_explicit.stderr}"
        )
        self.assertEqual(self._read_rsync_calls(), [])
        hc_calls = self._read_hc_calls()
        stdin_calls = [c for c in hc_calls if c["has_stdin"]]
        expected_ipa_chunks = (local_ipa_size + 4095) // 4096
        self.assertGreater(expected_ipa_chunks, 4)
        self.assertGreater(len(stdin_calls), expected_ipa_chunks)
        for call in stdin_calls:
            self.assertGreater(call["stdin_len"], 0)
            self.assertLessEqual(call["stdin_len"], 4096)

        state_dir = self.remote_home / "Library" / "Application Support" / "MypelessUpdater"
        manifest = uq.load_current_manifest(state_dir, "ios")
        self.assertIsNotNone(manifest)
        assert manifest is not None
        self.assertEqual(manifest["sha256"], local_ipa_sha)
        self.assertEqual(manifest["size"], local_ipa_size)
        staged_sha, staged_size = uq.compute_sha256(state_dir / "packages" / "ios" / manifest["filename"])
        self.assertEqual((staged_sha, staged_size), (local_ipa_sha, local_ipa_size))
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

        # 2. --transport hc (default --file-transfer auto) when rsync fails (even after partial write):
        #    transparently falls back to chunked hc exec -i, truncating partial bytes first.
        self._clear_logs()
        ipa2 = make_synthetic_ipa(
            self.artifacts_dir / "fallback.ipa",
            bundle_id="com.example.mypeless.remote",
            version="2.7.1",
            build="102",
            payload_salt=random.Random(102).randbytes(18_123),
        )
        ipa2_sha, ipa2_size = uq.compute_sha256(ipa2)
        self.assertGreater(ipa2_size, 4096 * 4)
        res_fallback = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--sync-script", "--ipa", str(ipa2)],
            extra_env={
                "HC_CHUNK_BYTES": "4096",
                "MOCK_HC_MAX_STDIN_BYTES": "8192",
                "MOCK_RSYNC_FAIL": "255",
                "MOCK_RSYNC_PARTIAL_BEFORE_FAIL": "1",
            },
        )
        self.assertEqual(
            res_fallback.returncode, 0, msg=f"stdout:\n{res_fallback.stdout}\nstderr:\n{res_fallback.stderr}"
        )
        # rsync attempted once with fast BatchMode SSH, then fallback cached for subsequent uploads.
        rsync_calls = self._read_rsync_calls()
        self.assertEqual(len(rsync_calls), 1)
        self.assertEqual(rsync_calls[0]["rsh"], "ssh -o BatchMode=yes -o ConnectTimeout=5")
        self.assertIn("falling back to chunked hc exec -i", res_fallback.stderr)

        hc_stdin_calls = [c for c in self._read_hc_calls() if c["has_stdin"]]
        self.assertGreater(len(hc_stdin_calls), 4)
        self.assertTrue(all(0 < c["stdin_len"] <= 4096 for c in hc_stdin_calls))
        manifest2 = uq.load_current_manifest(state_dir, "ios")
        self.assertIsNotNone(manifest2)
        assert manifest2 is not None
        self.assertEqual(manifest2["sha256"], ipa2_sha)
        self.assertEqual(manifest2["size"], ipa2_size)
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

        # 3. Verify mock hc rejects any chunk exceeding MOCK_HC_MAX_STDIN_BYTES (exit 6) and cleans up.
        self._clear_logs()
        ipa3 = make_synthetic_ipa(
            self.artifacts_dir / "oversized-chunk.ipa",
            version="2.7.2",
            build="103",
            payload_salt=random.Random(103).randbytes(20_000),
        )
        _, ipa3_size = uq.compute_sha256(ipa3)
        self.assertGreater(ipa3_size, 16384)
        res_oversized = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--ipa", str(ipa3)],
            extra_env={"HC_CHUNK_BYTES": "16384", "MOCK_HC_MAX_STDIN_BYTES": "8192"},
        )
        self.assertNotEqual(res_oversized.returncode, 0)
        self.assertIn("at most 8192 bytes piped in", res_oversized.stderr)
        # Previous manifest remains intact and remote temp dir cleaned up.
        self.assertEqual(uq.load_current_manifest(state_dir, "ios")["sha256"], ipa2_sha)
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

        # 4. Explicit --file-transfer rsync requires rsync without falling back to hc.
        self._clear_logs()
        res_no_fallback = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "rsync", "--ipa", str(ipa3)],
            extra_env={"MOCK_RSYNC_FAIL": "255"},
        )
        self.assertNotEqual(res_no_fallback.returncode, 0)
        self.assertEqual(len(self._read_rsync_calls()), 1)
        self.assertEqual([c for c in self._read_hc_calls() if c["has_stdin"]], [])
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

        # 5. Default 4 MiB HC_CHUNK_BYTES splits a >4 MiB payload into 2 chunks under the real 8 MiB hc cap.
        self._clear_logs()
        large_apk = self.artifacts_dir / "large-5mb.apk"
        large_apk.write_bytes(random.Random(104).randbytes(5 * 1024 * 1024 + 123))
        large_sha, large_size = uq.compute_sha256(large_apk)
        res_large = self._run_push(
            [
                "--host",
                "mock-mgmt",
                "--transport",
                "hc",
                "--file-transfer",
                "hc",
                "--apk",
                str(large_apk),
                "--version",
                "2.7.3",
                "--build",
                "104",
                "--bundle-id",
                "com.example.mypeless.android",
            ],
            extra_env={"MOCK_HC_MAX_STDIN_BYTES": str(8 * 1024 * 1024)},
        )
        self.assertEqual(res_large.returncode, 0, msg=res_large.stderr)
        large_chunks = [c["stdin_len"] for c in self._read_hc_calls() if c["has_stdin"]]
        self.assertEqual(large_chunks, [4 * 1024 * 1024, 1 * 1024 * 1024 + 123])
        and_manifest = uq.load_current_manifest(state_dir, "android")
        self.assertIsNotNone(and_manifest)
        assert and_manifest is not None
        self.assertEqual(and_manifest["sha256"], large_sha)
        self.assertEqual(and_manifest["size"], large_size)
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

    def test_push_ssh_prefers_rsync_and_falls_back_when_rsync_missing(self) -> None:
        ipa = make_synthetic_ipa(
            self.artifacts_dir / "ssh-mode.ipa",
            version="2.8.0",
            build="110",
            payload_salt=b"ssh-rsync-test",
        )
        ipa_sha, ipa_size = uq.compute_sha256(ipa)

        # 1. With rsync available, --transport ssh uses rsync -rzvP.
        res_with_rsync = self._run_push(
            ["--host", "mock-mgmt", "--transport", "ssh", "--sync-script", "--ipa", str(ipa)]
        )
        self.assertEqual(res_with_rsync.returncode, 0, msg=res_with_rsync.stderr)
        self.assertEqual(len(self._read_rsync_calls()), 2)
        self.assertTrue(all("-rzvP" in c["flags"] for c in self._read_rsync_calls()))

        # 2. When rsync is missing from PATH, --transport ssh falls back to ssh stdin stream.
        self._clear_logs()
        ipa2 = make_synthetic_ipa(
            self.artifacts_dir / "ssh-fallback.ipa",
            version="2.8.1",
            build="111",
            payload_salt=b"ssh-stdin-fallback",
        )
        ipa2_sha, ipa2_size = uq.compute_sha256(ipa2)
        res_no_rsync = self._run_push(
            ["--host", "mock-mgmt", "--transport", "ssh", "--ipa", str(ipa2)],
            extra_env={"PATH": self._build_path_without_rsync()},
        )
        self.assertEqual(res_no_rsync.returncode, 0, msg=res_no_rsync.stderr)
        self.assertEqual(self._read_rsync_calls(), [])
        self.assertIn("falling back to ssh stdin stream", res_no_rsync.stderr)
        ssh_stdin_calls = [c for c in self._read_ssh_calls() if c["stdin_len"] > 0]
        self.assertEqual(len(ssh_stdin_calls), 1)
        self.assertEqual(ssh_stdin_calls[0]["stdin_len"], ipa2_size)

        state_dir = self.remote_home / "Library" / "Application Support" / "MypelessUpdater"
        manifest = uq.load_current_manifest(state_dir, "ios")
        self.assertIsNotNone(manifest)
        assert manifest is not None
        self.assertEqual(manifest["sha256"], ipa2_sha)
        self.assertEqual(manifest["size"], ipa2_size)
        self.assertEqual(list(self.remote_tmp.iterdir()), [])

    def test_push_hc_fails_closed_on_zero_bytes_and_corruption(self) -> None:
        # 1. Script upload receives 0 bytes -> must fail non-zero and leave no file or temp file.
        res_zero_script = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--sync-script"],
            fault="drop_stdin",
        )
        self.assertNotEqual(res_zero_script.returncode, 0)
        self.assertIn("0 bytes", res_zero_script.stderr)
        remote_bin = self.remote_home / ".local" / "bin"
        self.assertFalse((remote_bin / "mypeless-update-queue.py").exists())
        self.assertEqual([p.name for p in remote_bin.iterdir()] if remote_bin.exists() else [], [])

        # Sync a clean script so we can test preserving it on corrupt re-sync + artifact failure modes.
        res_ok_sync = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--sync-script"]
        )
        self.assertEqual(res_ok_sync.returncode, 0, msg=res_ok_sync.stderr)
        remote_script = remote_bin / "mypeless-update-queue.py"
        orig_sha, orig_size = uq.compute_sha256(remote_script)

        # 2. Script re-sync receives same-length corrupted bytes -> fails closed, keeps existing script intact.
        res_corrupt_script = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--sync-script"],
            fault="corrupt_stdin",
        )
        self.assertNotEqual(res_corrupt_script.returncode, 0)
        self.assertIn("SHA-256 mismatch", res_corrupt_script.stderr)
        after_sha, after_size = uq.compute_sha256(remote_script)
        self.assertEqual((after_sha, after_size), (orig_sha, orig_size))
        self.assertEqual([p.name for p in remote_bin.iterdir()], ["mypeless-update-queue.py"])

        # 3. IPA artifact upload failure modes over chunked hc: 0 bytes, truncated, and SHA-256 corruption.
        ipa = make_synthetic_ipa(self.artifacts_dir / "fail-modes.ipa", payload_salt=b"corrupt-test")
        state_dir = self.remote_home / "Library" / "Application Support" / "MypelessUpdater"
        cases = [
            ("drop_stdin", "0 bytes"),
            ("truncate_stdin", "size mismatch"),
            ("corrupt_stdin", "SHA-256 mismatch"),
        ]
        for fault_mode, expected_err in cases:
            with self.subTest(transport="hc", fault=fault_mode):
                res = self._run_push(
                    ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--ipa", str(ipa)],
                    fault=fault_mode,
                )
                self.assertNotEqual(res.returncode, 0)
                self.assertIn(expected_err, res.stderr)
                self.assertFalse((state_dir / "current-ios.json").exists())
                self.assertEqual(list(self.remote_tmp.iterdir()), [])

        # 4. IPA & script failure modes over default rsync: fail closed even when rsync exits 0.
        rsync_cases = [
            ("drop", "0 bytes"),
            ("truncate", "size mismatch"),
            ("corrupt", "SHA-256 mismatch"),
        ]
        for fault_mode, expected_err in rsync_cases:
            with self.subTest(transport="rsync", fault=fault_mode):
                res = self._run_push(
                    ["--host", "mock-mgmt", "--ipa", str(ipa)],
                    extra_env={"MOCK_RSYNC_FAULT": fault_mode},
                )
                self.assertNotEqual(res.returncode, 0)
                self.assertIn(expected_err, res.stderr)
                self.assertFalse((state_dir / "current-ios.json").exists())
                self.assertEqual(list(self.remote_tmp.iterdir()), [])

    def test_push_hc_apk_version_passthrough_and_unknown_warning(self) -> None:
        res_sync = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--sync-script"]
        )
        self.assertEqual(res_sync.returncode, 0, msg=res_sync.stderr)

        state_dir = self.remote_home / "Library" / "Application Support" / "MypelessUpdater"
        apk = self.artifacts_dir / "app-release.apk"
        apk.write_bytes(b"SYNTHETIC-APK-BINARY-\x00\xff\x01\x02")
        apk_sha, apk_size = uq.compute_sha256(apk)

        # Explicit --version/--build/--bundle-id pass cleanly through.
        res_explicit = self._run_push(
            [
                "--host",
                "mock-mgmt",
                "--transport",
                "hc",
                "--file-transfer",
                "hc",
                "--apk",
                str(apk),
                "--version",
                "2.5.0",
                "--build",
                "88",
                "--bundle-id",
                "com.example.mypeless.android",
            ]
        )
        self.assertEqual(res_explicit.returncode, 0, msg=res_explicit.stderr)
        manifest = uq.load_current_manifest(state_dir, "android")
        self.assertIsNotNone(manifest)
        assert manifest is not None
        self.assertEqual(manifest["version"], "2.5.0")
        self.assertEqual(manifest["build"], "88")
        self.assertEqual(manifest["bundle_id"], "com.example.mypeless.android")
        self.assertEqual(manifest["sha256"], apk_sha)
        self.assertEqual(manifest["size"], apk_size)

        # Without --version/--build on a synthetic APK lacking manifest metadata -> warns clearly and still stages.
        res_unknown = self._run_push(
            ["--host", "mock-mgmt", "--transport", "hc", "--file-transfer", "hc", "--apk", str(apk)],
            extra_env={"HOME": str(self.root / "no-android-sdk-home"), "ANDROID_HOME": "", "ANDROID_SDK_ROOT": ""},
        )
        self.assertEqual(res_unknown.returncode, 0, msg=res_unknown.stderr)
        self.assertIn("Warning: Android APK metadata incomplete", res_unknown.stderr)
        manifest2 = uq.load_current_manifest(state_dir, "android")
        self.assertIsNotNone(manifest2)
        assert manifest2 is not None
        self.assertEqual(manifest2["sha256"], apk_sha)
        self.assertEqual(manifest2["size"], apk_size)


if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
"""Synthetic IPA regression tests. No local identities or devices required."""
import base64
import hashlib
import json
import os
from pathlib import Path
import plistlib
import struct
import subprocess
import sys
import tempfile
import unittest
import zipfile

SCRIPT = Path(__file__).with_name('ios-unsigned-template.py').resolve()
ROOT = 'Payload/Mypeless Remote.app/'
KEYBOARD = 'PlugIns/MypelessKeyboard.appex/'
TEAM = 'TESTTEAM99'
PRIVATE = 'org.example.private.remote'
DEVICE = '12345678-1234567890ABCDEF'
THIN = struct.pack('<8I', 0xfeedfacf, 0x100000c, 0, 2, 0, 0, 0, 0)
SIGNED = THIN[:16] + struct.pack('<8I', 1, 16, 0, 0, 0x1d, 16, 48, 0)
FAT = struct.pack('>12I', 0xcafebabe, 2, 1, 0, 48, 32, 0, 2, 0, 80, 48, 0) + THIN + SIGNED


def fixture(path, binary=SIGNED):
    with zipfile.ZipFile(path, 'w') as z:
        z.comment = TEAM.encode()
        for folder, suffix in [('', ''), (KEYBOARD, '.keyboard'), ('Watch/MypelessWatch.app/', '.watchkitapp'),
                               ('PlugIns/MypelessLiveActivity.appex/', '.liveactivity')]:
            info = dict(CFBundleIdentifier=PRIVATE + suffix, CFBundleExecutable='App',
                        CFBundleShortVersionString='1.2.3', CFBundleVersion='42',
                        IMEAppGroup='group.' + PRIVATE, ShareAppGroup='group.private.share',
                        ApplicationIdentifierPrefix=['PREFIX1234'], AppIdentifierPrefix=['PREFIX1234'])
            if not folder:
                info['CFBundleURLTypes'] = [dict(CFBundleURLName=PRIVATE, CFBundleURLSchemes=['mypeless-remote', 'mypeless'])]
            if folder.startswith('Watch'):
                info['WKCompanionAppBundleIdentifier'] = PRIVATE
            profile = dict(TeamIdentifier=[TEAM], TeamName='Private Owner', UUID='profile-id' + suffix,
                           ApplicationIdentifierPrefix=['PREFIX1234'], ProvisionedDevices=[DEVICE])
            z.writestr(ROOT + folder + 'Info.plist', plistlib.dumps(info))
            z.writestr(ROOT + folder + 'App', binary)
            z.writestr(ROOT + folder + 'embedded.mobileprovision', plistlib.dumps(profile))
        for file in ('_CodeSignature/CodeResources', 'CodeResources', 'old.xcent', '.DS_Store', '__MACOSX/a'):
            z.writestr(ROOT + file, TEAM)
        for file in ('Frameworks/F.framework/F', 'Frameworks/test.dylib'):
            z.writestr(ROOT + file, binary)
        packs = []
        for filename in ('base-zh.pack', 'base-en.pack', 'assoc-zh.pack'):
            data = filename.encode()
            z.writestr(ROOT + KEYBOARD + filename, data)
            packs.append(dict(file=filename, bytes=len(data), sha256=hashlib.sha256(data).hexdigest()))
        z.writestr(ROOT + KEYBOARD + 'ime-base-manifest.json', json.dumps(dict(tier='seed', packs=packs)))


class Template(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.source = self.work / 'signed.ipa'
        self.output = self.work / 'public.ipa'
        self.meta = self.work / 'meta.json'
        fixture(self.source)
        # Only the synthetic load command needs a stand-in for Apple's signer.
        self.stub = self.work / 'codesign'
        self.stub.write_text('#!/bin/sh\n[ "$1" = --remove-signature ] || exit 1\n'
                             'echo ' + THIN.hex() + ' | xxd -r -p > "$2"\n')
        self.stub.chmod(0o700)
        self.invoke('--manifest-out', str(self.meta))

    def invoke(self, *extra, fail=False):
        cmd = [sys.executable, str(SCRIPT), '--input', str(self.source), '--output', str(self.output),
               '--version', '1.2.3', '--build', '42', '--allow-missing-optional', *extra]
        result = subprocess.run(cmd, env=dict(os.environ, PATH=str(self.work) + ':' + os.environ['PATH']),
                                capture_output=True, text=True)
        self.assertEqual(bool(result.returncode), fail, result.stderr)
        if fail:
            self.assertRegex(result.stderr, r'^iOS template blocked: [a-zA-Z _-]+\n$')
            for marker in (TEAM, PRIVATE, DEVICE, 'Private Owner', 'PREFIX1234', str(self.work)):
                self.assertNotIn(marker, result.stderr + result.stdout)
        return result.stderr

    def test_clean(self):
        self.invoke('--verify-only')
        with zipfile.ZipFile(self.output) as z:
            self.assertFalse(z.comment)
            info = plistlib.loads(z.read(ROOT + 'Info.plist'))
            self.assertNotIn('ApplicationIdentifierPrefix', info)
            self.assertNotIn('AppIdentifierPrefix', info)
            self.assertEqual(z.read(ROOT + KEYBOARD + 'App'), THIN)
            self.assertEqual(z.read(ROOT + KEYBOARD + 'base-en.pack'), b'base-en.pack')
            self.assertEqual(plistlib.loads(z.read(ROOT + 'Watch/MypelessWatch.app/Info.plist'))['WKCompanionAppBundleIdentifier'],
                             'com.ybbapp.mypeless.remote')
        self.stub.write_text('#!/bin/sh\nexit 1\n')
        self.assertIn('signature removal', self.invoke(fail=True))

    def test_dev_and_share(self):
        self.invoke('--channel', 'dev', fail=True)
        beta = 'Payload/Mypeless Remote Beta.app/'
        with zipfile.ZipFile(self.source) as z:
            files = {name.replace(ROOT, beta): z.read(name) for name in z.namelist()}
        host = plistlib.loads(files[beta + 'Info.plist'])
        host['CFBundleURLTypes'][0]['CFBundleURLSchemes'] = ['mypeless-remote-beta']
        files[beta + 'Info.plist'] = plistlib.dumps(host)
        share = beta + 'PlugIns/MypelessShare.appex/'
        for filename in ('App', 'Info.plist', 'embedded.mobileprovision'):
            files[share + filename] = files[beta + KEYBOARD + filename]
        with zipfile.ZipFile(self.source, 'w') as z:
            for name, data in files.items():
                z.writestr(name, data)
        self.invoke('--channel', 'dev', '--manifest-out', str(self.meta))
        self.invoke('--channel', 'dev', '--verify-only')
        self.assertEqual(json.loads(self.meta.read_bytes())['components'],
                         ['host', 'keyboard', 'liveactivity', 'watch', 'share'])
        with zipfile.ZipFile(self.output) as z:
            self.assertEqual(plistlib.loads(z.read(share + 'Info.plist'))['CFBundleIdentifier'],
                             'com.ybbapp.mypeless.remote.beta.share')

    @unittest.skipUnless(sys.platform == 'darwin', 'macOS codesign')
    def test_system_codesign(self):
        self.stub.unlink()
        fixture(self.source, Path('/usr/bin/true').read_bytes())
        self.invoke()
        self.invoke('--verify-only')

    def test_leaks(self):
        clean = self.output.read_bytes()
        for name, data in [
            ('team', TEAM.lower().encode()), ('prefix', b'PREFIX1234'), ('device', DEVICE.replace('-', '').encode()),
            ('owner', b'Private Owner'), ('uuid', b'profile-id.watchkitapp'), ('bundle', PRIVATE.encode()),
            ('group', b'group.private.share'), ('home', b'/Users/synthetic/project'),
            ('binary.plist', plistlib.dumps({'x': [TEAM]}, fmt=plistlib.FMT_BINARY)),
            ('nested.plist', plistlib.dumps({'data': TEAM.encode()})),
            (KEYBOARD + 'utf16', TEAM.encode('utf-16le')), ('wide', DEVICE.encode('utf-16be')),
            ('comment', TEAM.encode()), ('embedded.mobileprovision', b''), ('_CodeSignature/a', b''),
            ('secret.p12', b''), ('../escape', b''), ('link', b'target'),
            ('thin.dylib', SIGNED), ('fat.dylib', FAT), ('truncated', FAT[:-1]),
        ]:
            with self.subTest(name=name):
                self.output.write_bytes(clean)
                with zipfile.ZipFile(self.output, 'a') as z:
                    if name == 'comment':
                        z.comment = data
                    else:
                        item = zipfile.ZipInfo(ROOT + name)
                        item.external_attr = (0o120777 if name == 'link' else 0o100755) << 16
                        z.writestr(item, data)
                error = self.invoke('--verify-only', fail=True)
                if name.endswith('.dylib'):
                    self.assertIn('LC_CODE_SIGNATURE', error)

    def test_generic_udid_pattern(self):
        clean = self.output.read_bytes()
        with zipfile.ZipFile(self.output, 'a') as z:
            z.writestr(ROOT + KEYBOARD + 'dictionary-sample', b'decdecdecadedecadedecade')
            z.writestr(ROOT + 'constant-sample', bytes.fromhex('aa') + b'0123456789abcdef01234567')
        self.invoke('--verify-only')

        for device in (DEVICE.replace('-', ''), '87654321-FEDCBA0987654321'):
            with self.subTest(device=device):
                self.output.write_bytes(clean)
                with zipfile.ZipFile(self.output, 'a') as z:
                    z.writestr(ROOT + 'device-sample', device.encode())
                self.assertIn('private marker', self.invoke('--verify-only', fail=True))

    def test_manifest(self):
        # Public RFC 8032 test vector 1, unrelated to release credentials.
        seed = bytes.fromhex('9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60')
        pub = bytes.fromhex('d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a')
        config = self.work / 'config.json'
        config.write_text(json.dumps({'updates': {'publicKey': base64.b64encode(pub).decode()}}))
        manifest = self.work / 'update-ios-unsigned.json'
        cmd = ['go', 'run', 'scripts/sign-update-manifest.go', '-ios-unsigned', '-ipa', str(self.output),
               '-template-meta', str(self.meta), '-manifest', str(manifest), '-config', str(config),
               '-version', '1.2.3', '-build', '42', '-tag', 'v1.2.3', '-channel', 'release',
               '-url', 'https://github.com/ybbapp/mypeless/releases/download/v1.2.3/mypeless-remote-1.2.3-unsigned.ipa']
        env = dict(os.environ, CGO_ENABLED='0', MYGO_UPDATER_PRIVATE_KEY=base64.b64encode(seed + pub).decode())
        subprocess.run(cmd, cwd=SCRIPT.parents[1], env=env, check=True)
        envelope = json.loads(manifest.read_bytes())
        self.assertEqual(set(envelope), {'payloadBase64', 'signature'})
        payload = json.loads(base64.b64decode(envelope['payloadBase64']))
        self.assertEqual(payload, dict(json.loads(self.meta.read_bytes()), tag='v1.2.3', url=cmd[-1]))
        self.assertEqual(payload['sha256'], hashlib.sha256(self.output.read_bytes()).hexdigest())
        self.assertEqual(len(base64.b64decode(envelope['signature'])), 64)
        self.output.write_bytes(b'changed after verification')
        rejected = subprocess.run(cmd, cwd=SCRIPT.parents[1], env=env, capture_output=True)
        self.assertNotEqual(rejected.returncode, 0)
        self.assertIn(b'IPA differs', rejected.stderr)


if __name__ == '__main__':
    unittest.main(verbosity=2)

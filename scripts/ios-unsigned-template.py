#!/usr/bin/env python3
"""Clean or independently verify a public IPA using the private IPA as baseline."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import ssl
import stat
import struct
import subprocess
import sys
import tempfile
import unicodedata
import zipfile

BASE = 'com.ybbapp.mypeless.remote'
PARTS = {
    'host': ('', ''),
    'keyboard': ('PlugIns/MypelessKeyboard.appex/', '.keyboard'),
    'liveactivity': ('PlugIns/MypelessLiveActivity.appex/', '.liveactivity'),
    'watch': ('Watch/MypelessWatch.app/', '.watchkitapp'),
    'share': ('PlugIns/MypelessShare.appex/', '.share'),
}


class Blocked(Exception):
    pass


def check(ok, category):
    if not ok:
        raise Blocked(category)


def macho(data, audit=False, nested=False):
    for order in ('>', '<'):
        magic = int.from_bytes(data[:4], 'big' if order == '>' else 'little')
        if magic in (0xfeedface, 0xfeedfacf, 0xcafebabe, 0xcafebabf):
            break
    else:
        return False
    if magic in (0xcafebabe, 0xcafebabf):
        count, = struct.unpack_from(order + 'I', data, 4)
        width = 32 if magic == 0xcafebabf else 20
        check(not nested and 0 < count <= 64, 'fat header')
        end = 8 + count * width
        slices = [struct.unpack_from(order + ('QQ' if width == 32 else 'II'), data, 16 + i * width)
                  for i in range(count)]
        for start, size in sorted(slices):
            check(start >= end and start + size <= len(data), 'fat bounds')
            end = start + size
            check(macho(memoryview(data)[start:end], audit, True), 'fat slice')
        return True
    pos = 32 if magic == 0xfeedfacf else 28
    count, size = struct.unpack_from(order + 'II', data, 16)
    end = pos + size
    check(end <= len(data) and count <= size // 8, 'Mach-O header')
    for _ in range(count):
        cmd, length = struct.unpack_from(order + 'II', data, pos)
        check(not audit or cmd != 0x1d, 'LC_CODE_SIGNATURE')
        check(length >= 8 and length % 4 == 0 and pos + length <= end, 'load command')
        pos += length
    check(pos == end, 'load commands')
    return True


def entries(archive):
    items = archive.infolist()
    check(archive.fp.seek(0, 2) <= 512 << 20 and len(items) <= 10000 and
          sum(i.file_size for i in items) <= 1 << 30, 'archive limit')
    seen = set()
    files = set()
    directories = {}
    for item in items:
        name = unicodedata.normalize('NFKC', item.orig_filename).casefold().removesuffix('/')
        check(name not in seen and not {'', '.', '..'}.intersection(name.split('/')) and
              not re.search(r'[\\:\x00-\x1f]', name), 'archive path')
        seen.add(name)
        parts = name.split('/')
        original = item.filename.rstrip('/').split('/')
        check(len(original) == len(parts) <= 128, 'archive depth')
        for i in range(1, len(parts) + int(item.is_dir())):
            key = '/'.join(parts[:i])
            spelling = '/'.join(original[:i])
            check(directories.setdefault(key, spelling) == spelling, 'directory alias')
        if not item.is_dir():
            files.add(name)
        kind = stat.S_IFMT(item.external_attr >> 16)
        check(kind in (0, stat.S_IFDIR if item.is_dir() else stat.S_IFREG), 'archive type')
    check(not files.intersection(directories), 'archive collision')
    return items


def discarded(name):
    return any(p in {'__macosx', '.ds_store', '_codesignature', 'coderesources'} or
               p.startswith('._') or p.endswith(('.mobileprovision', '.provisionprofile', '.xcent', '.entitlements'))
               for p in name.lower().split('/'))


def profile(data):
    if not data.startswith((b'<?xml', b'bplist', b'<plist')):
        data = subprocess.run(['security', 'cms', '-D'], input=data, capture_output=True, check=True).stdout
    return plistlib.loads(data)


def baseline(source):
    values = {os.path.expanduser('~'), '/Users/', '/home/'}
    if os.getenv('USER'):
        values.add('/' + os.environ['USER'] + '/')
    profiles = set()
    bundles = set()
    for item in entries(source):
        name = item.filename.lower()
        if name.endswith(('.mobileprovision', '.provisionprofile')):
            p = profile(source.read(item))
            prefixes = p.get('ApplicationIdentifierPrefix') or p.get('AppIdentifierPrefix')
            check(p['TeamIdentifier'] and prefixes and p['UUID'], 'profile baseline')
            profiles.add(name)
            values.update(v.rstrip('.') for v in p['TeamIdentifier'] + prefixes)
            values.update([p['UUID'], p['UUID'].replace('-', ''), p.get('TeamName', '')])
            for device in p.get('ProvisionedDevices', []):
                compact = device.replace('-', '')
                values.update([device, compact, compact[:8] + '-' + compact[8:]])
            ent = p.get('Entitlements', {})
            identifier = ent.get('application-identifier', '').partition('.')[2]
            if identifier and '*' not in identifier and not identifier.startswith(BASE):
                values.add(identifier)
            values.update(ent.get('com.apple.security.application-groups', []))
            values.update(g for g in ent.get('keychain-access-groups', []) if '*' not in g)
            for cert in p.get('DeveloperCertificates', []):
                with tempfile.NamedTemporaryFile() as pem:
                    pem.write(ssl.DER_cert_to_PEM_cert(cert).encode())
                    pem.flush()
                    subject = ssl._ssl._test_decode_cert(pem.name)['subject']
                for fields in subject:
                    values.update(v for k, v in fields if k in ('organizationName', 'organizationalUnitName', 'commonName'))
        elif name.endswith(('.app/info.plist', '.appex/info.plist')):
            bundles.add(name[:-10] + 'embedded.mobileprovision')
            info = plistlib.loads(source.read(item))
            bid = info['CFBundleIdentifier']
            if bid not in {BASE + beta + suffix for beta in ('', '.beta') for _, suffix in PARTS.values()}:
                values.add(bid)
            values.update(v for k, v in info.items() if k.endswith('AppGroup') and v)
            for url in info.get('CFBundleURLTypes', []):
                url_name = url.get('CFBundleURLName', '')
                if url_name and not url_name.startswith(BASE) and '.' in url_name:
                    values.add(url_name)
    check(bundles and bundles <= profiles, 'missing private baseline')
    return {unicodedata.normalize('NFC', v).casefold() for v in values if v}


def scanner(values):
    needles = {unicodedata.normalize(form, v).encode(enc) for v in values
               for form in ('NFC', 'NFD') for enc in ('utf8', 'utf-16le', 'utf-16be')}
    pattern = re.compile(rb'(?<![a-f0-9])[a-f0-9]{8}-?[a-f0-9]{16}(?![a-f0-9])|com\.ybbapp\.mypeless\.[a-z0-9]+\.remote')

    def scan(data):
        lower = data.lower()
        check(not any(n in lower for n in needles) and not pattern.search(lower), 'private marker')
        check(not re.search(rb'-----begin [a-z0-9 ]*(certificate|private key|pkcs7)-----', lower) and
              not re.match(rb'\x30\x82..(?:\x30\x82|\x02\x01\x03\x30|\x06\x09\x2a\x86)', data, re.S) and
              not data.startswith((b'PK\x03\x04', b'\x1f\x8b')),
              'certificate or archive')
    return scan


def scan_fields(value, scan):
    if isinstance(value, dict):
        for key, child in value.items():
            scan_fields(key, scan)
            scan_fields(child, scan)
    elif isinstance(value, list):
        for child in value:
            scan_fields(child, scan)
    elif isinstance(value, str):
        scan(unicodedata.normalize('NFC', value).casefold().encode())
    elif isinstance(value, bytes):
        scan(value)


def normalize(info, component, base):
    for key in list(info):
        if key.endswith('AppGroup') or key in (
                'TeamIdentifier', 'ApplicationIdentifierPrefix', 'AppIdentifierPrefix', 'ProvisionedDevices'):
            del info[key]
    if component:
        info['CFBundleIdentifier'] = base + PARTS[component][1]
        for url in info.get('CFBundleURLTypes', []):
            url['CFBundleURLName'] = base
        if component == 'watch':
            info['WKCompanionAppBundleIdentifier'] = base


def clean(source, target, root, base, paths):
    with zipfile.ZipFile(target, 'w') as dest, tempfile.TemporaryDirectory() as work:
        for item in source.infolist():
            name = item.filename
            if item.is_dir() or not name.startswith('Payload/') or discarded(name):
                continue
            check(name.startswith(root), 'unexpected payload')
            data = source.read(item)
            executable = item.external_attr >> 16 & 0o111
            if name.endswith('/Info.plist'):
                info = plistlib.loads(data)
                normalize(info, paths.get(name), base)
                data = plistlib.dumps(info, fmt=plistlib.FMT_BINARY)
            elif macho(data):
                binary = Path(work) / 'binary'
                binary.write_bytes(data)
                binary.chmod(0o700)
                result = subprocess.run(['codesign', '--remove-signature', str(binary)], capture_output=True)
                check(result.returncode == 0, 'signature removal')
                data = binary.read_bytes()
                executable = True
            entry = zipfile.ZipInfo(name)
            entry.external_attr = (stat.S_IFREG | (0o755 if executable else 0o644)) << 16
            dest.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED)


def verify_seed(archive, keyboard):
    meta = json.loads(archive.read(keyboard + 'ime-base-manifest.json'))
    check(meta['tier'] == 'seed', 'IME tier')
    packs = {p['file']: p for p in meta['packs']}
    limits = {'base-zh.pack': 2306867, 'base-en.pack': 576716, 'assoc-zh.pack': 262144}
    check(packs.keys() == limits.keys() and len(meta['packs']) == 3, 'seed packs')
    for filename, limit in limits.items():
        data = archive.read(keyboard + filename)
        check(0 < len(data) <= limit and len(data) == packs[filename]['bytes'] and
              hashlib.sha256(data).hexdigest() == packs[filename]['sha256'], 'seed digest')


def verify(target, values, args, root, base, paths):
    scan = scanner(values)
    components = set()
    binaries = set()
    expected = set()
    with zipfile.ZipFile(target) as archive:
        check(not archive.comment, 'zip comment')
        archive.fp.seek(-22, os.SEEK_END)
        check(archive.fp.read(4) == b'PK\x05\x06', 'zip trailer')
        offset = 0
        for item in entries(archive):
            name = item.filename
            # The writer emits contiguous local records without extra fields or descriptors.
            header = item.FileHeader()
            archive.fp.seek(offset)
            check(item.header_offset == offset and archive.fp.read(len(header)) == header, 'zip local header')
            offset += len(header) + item.compress_size
            scan_fields(name, scan)
            check(name.startswith(root) and not discarded(name) and not item.extra and not item.comment,
                  'forbidden entry')
            check(not name.lower().endswith(('.p12', '.pfx', '.cer', '.crt', '.pem', '.key', '.der', '.p7b', '.p7s', '.cms', '.zip', '.ipa')), 'certificate or archive')
            for i, part in enumerate(name.split('/')):
                if part.lower().endswith(('.app', '.appex')):
                    path = '/'.join(name.split('/')[:i+1]) + '/Info.plist'
                    check(path in paths and path in archive.NameToInfo, 'unknown component')
            data = archive.read(item)
            scan(data)
            if macho(data, audit=True):
                check(item.external_attr >> 16 & 0o111, 'executable mode')
                binaries.add(name)
            if name.lower().endswith('.json'):
                scan_fields(json.loads(data), scan)
            if name.lower().endswith('.plist') or data.startswith(b'bplist00'):
                info = plistlib.loads(data)
                scan_fields(info, scan)
                if name.endswith('/Info.plist'):
                    original = plistlib.loads(data)
                    normalize(info, paths.get(name), base)
                    check(info == original, 'bundle metadata')
                if name in paths:
                    component = paths[name]
                    components.add(component)
                    check(info['CFBundleShortVersionString'] == args.version and info['CFBundleVersion'] == args.build,
                          'component version')
                    executable = info['CFBundleExecutable']
                    check('/' not in executable, 'executable path')
                    expected.add(name[:-10] + executable)
                    if component == 'host':
                        schemes = {s for url in info['CFBundleURLTypes'] for s in url['CFBundleURLSchemes']}
                        check(schemes == ({'mypeless-remote-beta'} if args.channel == 'dev' else {'mypeless-remote', 'mypeless'}), 'channel')
        check(offset == archive.start_dir, 'zip layout')
        check(expected <= binaries, 'missing executable')
        for name in binaries - expected:
            check(name.endswith('.dylib') or '.framework/' in name, 'unexpected executable')
        required = {'host', 'keyboard'} if args.allow_missing_optional else set(PARTS)
        check(required <= components, 'missing component')
        verify_seed(archive, root + PARTS['keyboard'][0])
    return [key for key in PARTS if key in components]


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument('--input', type=Path, required=True, help='private signed IPA (also required for verification)')
    parser.add_argument('--output', type=Path, required=True, help='public IPA to build or verify')
    parser.add_argument('--verify-only', action='store_true')
    parser.add_argument('--manifest-out', type=Path)
    parser.add_argument('--version', required=True)
    parser.add_argument('--build', required=True)
    parser.add_argument('--channel', choices=['release', 'dev'], default='release')
    parser.add_argument('--allow-missing-optional', action='store_true')
    args = parser.parse_args()
    dev = args.channel == 'dev'
    root = 'Payload/Mypeless Remote' + (' Beta' if dev else '') + '.app/'
    base = BASE + ('.beta' if dev else '')
    paths = {root + directory + 'Info.plist': key for key, (directory, _) in PARTS.items()}
    check(args.input.resolve() != args.output.resolve(), 'input collision')
    if args.manifest_out:
        check(args.manifest_out.resolve() not in (args.input.resolve(), args.output.resolve()), 'metadata collision')
    with tempfile.TemporaryDirectory(dir=args.output.parent) as work:
        target = args.output if args.verify_only else Path(work) / 'public.ipa'
        with zipfile.ZipFile(args.input) as source:
            values = baseline(source)
            if not args.verify_only:
                clean(source, target, root, base, paths)
        components = verify(target, values, args, root, base, paths)
        if args.manifest_out:
            meta = dict(schema=1, target='ios-unsigned', channel=args.channel, version=args.version,
                        buildNumber=args.build, components=components, size=target.stat().st_size,
                        sha256=hashlib.sha256(target.read_bytes()).hexdigest())
            args.manifest_out.write_text(json.dumps(meta) + '\n')
        if not args.verify_only:
            target.replace(args.output)


if __name__ == '__main__':
    try:
        main()
    except Blocked as error:
        sys.exit('iOS template blocked: ' + str(error))
    except Exception:
        sys.exit('iOS template blocked: invalid input or tool failure')

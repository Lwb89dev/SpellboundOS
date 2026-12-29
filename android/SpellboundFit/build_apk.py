#!/usr/bin/env python3
"""Build and sign an installable SpellboundFit APK, debug or --release, using Android SDK build-tools.

Runs offline (once the speech recognisers are in build/android) using aapt2, javac, d8, zipalign, keytool and apksigner.
"""
import argparse
import ast
import getpass
import hashlib
import re
from pathlib import Path
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request
import zipfile


# The effects engine lives once, in <repo>/fx. The APK ships the pieces the in-app
# WebView preview needs, staged next to the app's own effects.html at build time.
FX_ASSET_FILES = ('font5x7.js', 'spellbound-fx.js', 'render-raster.js', 'render-canvas.js')


def stage_assets(project_dir: str, assets_dir: str) -> list[str]:
    """Copy app/src/main/assets plus the shared fx scripts into assets_dir."""
    own = os.path.join(project_dir, 'app', 'src', 'main', 'assets')
    if os.path.isdir(own):
        shutil.copytree(own, assets_dir, dirs_exist_ok=True)
    fx_src = os.path.normpath(os.path.join(project_dir, '..', '..', 'fx'))
    fx_dst = os.path.join(assets_dir, 'fx')
    os.makedirs(fx_dst, exist_ok=True)
    staged = []
    for name in FX_ASSET_FILES:
        src = os.path.join(fx_src, name)
        if not os.path.exists(src):
            raise FileNotFoundError(f'Missing shared effects file {src}')
        shutil.copyfile(src, os.path.join(fx_dst, name))
        staged.append(f'assets/fx/{name}')
    stage_face_font(project_dir, assets_dir)
    return staged


def stage_face_font(project_dir: str, assets_dir: str) -> None:
    """The preview and the watch use the same bitmap glyphs."""
    source = Path(project_dir).resolve().parents[1] / 'pixel-watch3' / 'display.go'
    font = source.read_text().split('var font5x7 =', 1)[1].split('func ', 1)[0]
    rows = bytearray(95 * 7)
    for char, glyph in re.findall(r"^\s*('(?:\\.|[^'])+'): \{([^}]+)\}", font, re.M):
        index = (ord(ast.literal_eval(char)) - 32) * 7
        rows[index:index + 7] = bytes(int(value.strip(), 0) for value in glyph.split(','))
    if len(rows) != 665 or not any(rows[(ord('0')-32)*7:(ord('0')-31)*7]):
        raise RuntimeError('Could not generate the watch face font')
    path = Path(assets_dir) / 'face' / 'font.bin'
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(rows)


def find_sdk_tools(sdk_root: str) -> dict[str, str]:
    android_jar = os.path.join(sdk_root, 'platforms', 'android-35', 'android.jar')
    if not os.path.exists(android_jar):
        raise FileNotFoundError(f'Missing {android_jar}')

    bt_root = os.path.join(sdk_root, 'build-tools')
    versions = sorted(os.listdir(bt_root))
    if not versions:
        raise FileNotFoundError(f'No Android build-tools under {bt_root}')
    bt_dir = os.path.join(bt_root, versions[-1])

    tools = {
        'android_jar': android_jar,
        'aapt2': os.path.join(bt_dir, 'aapt2'),
        'd8': os.path.join(bt_dir, 'd8'),
        'zipalign': os.path.join(bt_dir, 'zipalign'),
        'apksigner': os.path.join(bt_dir, 'apksigner'),
        'javac': shutil.which('javac') or '',
        'keytool': shutil.which('keytool') or '',
    }
    for name, path in tools.items():
        if not path or not os.path.exists(path):
            raise FileNotFoundError(f'Required tool {name!r} not found ({path!r})')
    return tools


def run_checked(cmd: list[str], env: dict[str, str] | None = None) -> str:
    res = subprocess.run(cmd, capture_output=True, text=True, env=env)
    if res.returncode != 0:
        raise RuntimeError(f'Command failed ({res.returncode}): {" ".join(cmd)}\n{res.stdout}\n{res.stderr}')
    return res.stdout


def build_nostr_libraries(project_dir: str, sdk_root: str, output: str) -> list[tuple[str, str]]:
    """Build the same pinned Go Nostr stack for both Android APK builders."""
    sdk = Path(sdk_root)
    ndk_override = os.environ.get('ANDROID_NDK_HOME')
    ndks = sorted((sdk / 'ndk').glob('28.*'), reverse=True)
    ndk = Path(ndk_override) if ndk_override else next(iter(ndks), None)
    if ndk is None:
        raise FileNotFoundError('Android NDK 28 is required (or set ANDROID_NDK_HOME)')
    compiler = next(iter((ndk / 'toolchains/llvm/prebuilt').glob('*/bin')), None)
    if compiler is None:
        raise FileNotFoundError(f'NDK compiler missing under {ndk}')
    go = os.environ.get('GO') or shutil.which('go')
    if not go:
        raise FileNotFoundError('Go 1.25+ is required (or set GO to its executable)')
    module = Path(project_dir).resolve().parents[1] / 'pixel-watch3'
    architectures = {
        'arm64-v8a': ('arm64', 'aarch64-linux-android'),
        'armeabi-v7a': ('arm', 'armv7a-linux-androideabi'),
        'x86_64': ('amd64', 'x86_64-linux-android'),
        'x86': ('386', 'i686-linux-android'),
    }
    libraries = []
    for abi, (arch, triple) in architectures.items():
        target = Path(output).resolve() / abi / 'libspellbound_nostr.so'
        target.parent.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ, GOOS='android', GOARCH=arch, CGO_ENABLED='1',
                   CC=str(compiler / f'{triple}26-clang'))
        res = subprocess.run([go, 'build', '-mod=readonly', '-trimpath', '-buildmode=c-shared',
                              '-ldflags=-s -w', '-o', str(target), './cmd/companion-nostr'],
                             cwd=module, env=env, capture_output=True, text=True)
        if res.returncode:
            raise RuntimeError(f'Building Nostr library for {abi} failed:\n{res.stderr}')
        target.with_suffix('.h').unlink(missing_ok=True)
        libraries.append((str(target), f'lib/{abi}/{target.name}'))
    return libraries


# The on-phone speech recogniser. Pinned by commit and checksum, fetched once
# into build/android/whisper (the only step of this build that may need the net).
WHISPER_COMMIT = '96ec4d9823e9d0211944172da35f9f29134af990'  # v1.9.6
WHISPER_SHA256 = '4d46e659151f31535b3947e322a58b0c604d3cbe93dfb284294e989a19d25ad7'
WHISPER_URL = f'https://github.com/ggml-org/whisper.cpp/archive/{WHISPER_COMMIT}.tar.gz'
# Decoding one token at a time is too little work to share: on a Pixel 10 one
# thread takes 1 ms a token, five take 55 ms waiting for each other.
SPEECH_THREADS = ('        if (!ggml_graph_compute_helper(sched, gf, n_threads)) {',
                  '        if (!ggml_graph_compute_helper(sched, gf, 1)) {')


def whisper_source(project_dir: str) -> Path:
    """The pinned whisper.cpp tree, checked and adapted."""
    cache = Path(project_dir).resolve().parents[1] / 'build' / 'android' / 'whisper'
    source = cache / f'whisper.cpp-{WHISPER_COMMIT}'
    ready = source / '.ready-parakeet'
    if ready.exists():
        return source
    cache.mkdir(parents=True, exist_ok=True)
    archive = cache / f'{WHISPER_COMMIT}.tar.gz'
    if not archive.exists():
        with urllib.request.urlopen(WHISPER_URL, timeout=60) as response:
            data = response.read()
        if hashlib.sha256(data).hexdigest() != WHISPER_SHA256:
            raise RuntimeError('whisper.cpp archive: checksum mismatch')
        archive.write_bytes(data)
    elif hashlib.sha256(archive.read_bytes()).hexdigest() != WHISPER_SHA256:
        raise RuntimeError(f'{archive}: checksum mismatch')
    with tarfile.open(archive) as tar:
        tar.extractall(cache, filter='data')
    main = source / 'src' / 'parakeet.cpp'
    text = main.read_text()
    if text.count(SPEECH_THREADS[0]) != 2:
        raise RuntimeError('whisper.cpp changed: review SPEECH_THREADS')
    main.write_text(text.replace(*SPEECH_THREADS))
    ready.touch()
    return source


# The light speech recogniser, in Rust, pinned the same way: the source by its
# commit (git checks what it fetches against it), the compiler by its version
# and Android's standard library, which must match it, by checksum.
TINYASR_COMMIT = 'c2e03f26442ab2e4b9e14c3919a85eede2f86d84'
TINYASR_URL = 'https://github.com/dkaraush/tinyasr'
RUST_VERSION = '1.100.0'
RUST_STD = f'rust-std-{RUST_VERSION}-aarch64-linux-android'
RUST_STD_SHA256 = '5e7503cc0cb87b710457d13ec97b2e7729a1210a2fdce9ad99bd0c86e0f69186'


def tinyasr_source(cache: Path) -> Path:
    """The pinned tinyasr sources, without the gigabytes of models next to them."""
    source = cache / f'tinyasr-{TINYASR_COMMIT}'
    git = ['git', '-C', str(source)]
    if not (source / '.git').is_dir():
        run_checked(['git', 'init', '-q', str(source)])
        run_checked(git + ['remote', 'add', 'origin', TINYASR_URL])
    if not (source / '.git' / 'ready').exists():
        run_checked(git + ['sparse-checkout', 'set', 'src', 'include'])
        run_checked(git + ['fetch', '-q', '--depth', '1', '--filter=blob:none', 'origin', TINYASR_COMMIT])
        run_checked(git + ['checkout', '-q', '--detach', TINYASR_COMMIT])
        (source / '.git' / 'ready').touch()
    if (run_checked(git + ['rev-parse', 'HEAD']).strip() != TINYASR_COMMIT
            or run_checked(git + ['status', '--porcelain']).strip()):
        raise RuntimeError(f'{source} is not the pinned commit')
    return source


def rust_compiler() -> list[str]:
    """The pinned rustc: $RUSTC, the one on the PATH or one that rustup already has."""
    rustup = shutil.which('rustup') or str(Path.home() / '.cargo' / 'bin' / 'rustup')
    for command in ([os.environ.get('RUSTC', '')], [shutil.which('rustc') or ''],
                    [rustup, 'run', RUST_VERSION, 'rustc']):
        if not command[0] or not os.path.exists(command[0]):
            continue
        res = subprocess.run(command + ['--version'], capture_output=True, text=True)
        if res.returncode == 0 and res.stdout.startswith(f'rustc {RUST_VERSION} '):
            return command
    raise FileNotFoundError(f'Rust {RUST_VERSION} is required for the light speech recogniser '
                            f'(rustup toolchain install {RUST_VERSION} --profile minimal)')


def rust_android_std(cache: Path) -> Path:
    """Rust's standard library for arm64 Android, kept in the build folder."""
    sysroot = cache / RUST_STD / 'rust-std-aarch64-linux-android'
    ready = cache / f'{RUST_STD}.ready'
    if ready.exists():
        return sysroot
    archive = cache / f'{RUST_STD}.tar.xz'
    if not archive.exists():
        with urllib.request.urlopen(f'https://static.rust-lang.org/dist/{RUST_STD}.tar.xz', timeout=60) as response:
            data = response.read()
        if hashlib.sha256(data).hexdigest() != RUST_STD_SHA256:
            raise RuntimeError('Rust standard library: checksum mismatch')
        archive.write_bytes(data)
    elif hashlib.sha256(archive.read_bytes()).hexdigest() != RUST_STD_SHA256:
        raise RuntimeError(f'{archive}: checksum mismatch')
    with tarfile.open(archive) as tar:
        tar.extractall(cache, filter='data')
    ready.touch()
    return sysroot


def build_tinyasr(project_dir: str) -> tuple[Path, Path]:
    """tinyasr as a static library for arm64: its source tree and the library."""
    cache = Path(project_dir).resolve().parents[1] / 'build' / 'android' / 'tinyasr'
    cache.mkdir(parents=True, exist_ok=True)
    source = tinyasr_source(cache)
    library = cache / 'libtinyasr.a'
    # One crate without dependencies or build script: no need for cargo. The
    # names of the folders stay out of the library.
    run_checked(rust_compiler() + [
        '--crate-name', 'tinyasr', '--crate-type', 'staticlib', '--edition', '2024',
        '--target', 'aarch64-linux-android', '--sysroot', str(rust_android_std(cache)),
        '--cfg', 'feature="std"', '--cfg', 'feature="c-api"', '--cap-lints', 'allow',
        '-C', 'opt-level=3', '-C', 'codegen-units=1', '-C', 'lto=fat', '-C', 'panic=abort',
        f'--remap-path-prefix={source}=tinyasr', '-o', str(library), str(source / 'src' / 'lib.rs')])
    return source, library


def build_speech_library(project_dir: str, sdk_root: str, output: str) -> list[tuple[str, str]]:
    """The speech recognisers, for arm64 only: the other ABIs are too slow for them."""
    ndk_override = os.environ.get('ANDROID_NDK_HOME')
    ndks = sorted((Path(sdk_root) / 'ndk').glob('28.*'), reverse=True)
    ndk = Path(ndk_override) if ndk_override else next(iter(ndks), None)
    bundled = sorted((Path(sdk_root) / 'cmake').glob('*/bin'), reverse=True)
    cmake = shutil.which('cmake') or (str(bundled[0] / 'cmake') if bundled else '')
    if ndk is None or not cmake:
        raise FileNotFoundError('Android NDK 28 and CMake 3.22+ are required for the speech recogniser')
    source = whisper_source(project_dir)
    tinyasr, tinyasr_library = build_tinyasr(project_dir)
    work = source.parent / 'speech-arm64'
    run_checked([cmake, '-S', str(Path(project_dir).resolve() / 'speech'), '-B', str(work),
                 f'-DCMAKE_TOOLCHAIN_FILE={ndk}/build/cmake/android.toolchain.cmake',
                 '-DANDROID_ABI=arm64-v8a', '-DANDROID_PLATFORM=android-26',
                 '-DCMAKE_BUILD_TYPE=Release', f'-DWHISPER_SRC={source}',
                 f'-DTINYASR_SRC={tinyasr}', f'-DTINYASR_LIB={tinyasr_library}'])
    run_checked([cmake, '--build', str(work), '--target', 'spellbound_speech', '--parallel'])
    built = (work / 'libspellbound_speech.so').read_bytes()
    if b'libparakeet.so' in built or b'libggml' in built or b'libc++_shared' in built:
        raise RuntimeError('the speech library must carry whisper.cpp inside')
    target = Path(output).resolve() / 'arm64-v8a' / 'libspellbound_speech.so'
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(work / target.name, target)
    return [(str(target), f'lib/arm64-v8a/{target.name}')]


def app_version(project_dir: str) -> tuple[str, str]:
    """Version code and name, written once in app/build.gradle."""
    gradle = (Path(project_dir) / 'app' / 'build.gradle').read_text()
    code = re.search(r'^\s*versionCode (\d+)$', gradle, re.M)
    name = re.search(r'^\s*versionName "([^"]+)"$', gradle, re.M)
    if not code or not name:
        raise RuntimeError('versionCode or versionName missing in app/build.gradle')
    return code[1], name[1]


# The release key lives outside the repository. Its certificate is public: an
# APK signed with any other key could not update the installed app.
RELEASE_ALIAS = 'spellboundfit'
RELEASE_CERT_SHA256 = 'd9401071e134c34d3d7d2dceb09f6f28c3201936412a56d60eebb50da181bce0'
PASSWORD_ENV = 'SPELLBOUNDFIT_KEYSTORE_PASSWORD'


def release_signing(project_dir: str) -> tuple[str, str]:
    """The release keystore and its password, from the environment or typed in."""
    default = Path(project_dir).resolve().parents[2] / 'keystores' / 'spellboundfit' / 'spellboundfit-release.jks'
    keystore = Path(os.environ.get('SPELLBOUNDFIT_KEYSTORE') or default)
    if not keystore.is_file():
        raise FileNotFoundError(f'Release keystore not found: {keystore} (set SPELLBOUNDFIT_KEYSTORE)')
    password = os.environ.get(PASSWORD_ENV)
    if not password and sys.stdin.isatty():
        password = getpass.getpass('Release keystore password: ')
    if not password:
        raise RuntimeError(f'The release keystore needs its password in {PASSWORD_ENV}')
    return str(keystore), password


def debug_signing(tools: dict[str, str], out_apk: str) -> tuple[str, str]:
    keystore = os.path.join(os.path.dirname(os.path.abspath(out_apk)), 'debug.keystore')
    if not os.path.exists(keystore):
        run_checked([
            tools['keytool'], '-genkeypair', '-v',
            '-keystore', keystore,
            '-storepass', 'android', '-keypass', 'android',
            '-alias', 'spellbounddebug',
            '-keyalg', 'RSA', '-keysize', '2048', '-validity', '10000',
            '-dname', 'CN=SpellboundFit Debug,O=SpellboundOS,C=IT',
        ])
    return keystore, 'android'


def check_release(tools: dict[str, str], apk: str, badging: str) -> None:
    """Refuse a release that could not be handed out."""
    certs = run_checked([tools['apksigner'], 'verify', '--print-certs', apk])
    if re.findall(r'certificate SHA-256 digest: (\w+)', certs) != [RELEASE_CERT_SHA256]:
        raise RuntimeError('not signed with the release key')
    if 'application-debuggable' in badging:
        raise RuntimeError('a release must not be debuggable')
    home = str(Path.home()).encode()
    with zipfile.ZipFile(apk) as zf:
        for name in zf.namelist():
            if home in zf.read(name):
                raise RuntimeError(f'{name} carries the path of the home directory')


def build_apk(project_dir: str, out_apk: str, sdk_root: str, release: bool = False) -> str:
    tools = find_sdk_tools(sdk_root)
    version_code, version_name = app_version(project_dir)
    app_main = os.path.join(project_dir, 'app', 'src', 'main')
    manifest = os.path.join(app_main, 'AndroidManifest.xml')
    res_dir = os.path.join(app_main, 'res')
    java_dir = os.path.join(app_main, 'java')

    os.makedirs(os.path.dirname(os.path.abspath(out_apk)), exist_ok=True)
    keystore, password = release_signing(project_dir) if release else debug_signing(tools, out_apk)

    with tempfile.TemporaryDirectory() as tmp:
        libraries = build_nostr_libraries(project_dir, sdk_root, os.path.join(tmp, 'nostr-libs'))
        libraries += build_speech_library(project_dir, sdk_root, os.path.join(tmp, 'nostr-libs'))
        res_zip = os.path.join(tmp, 'res.zip')
        gen_java = os.path.join(tmp, 'gen')
        classes_dir = os.path.join(tmp, 'classes')
        dex_dir = os.path.join(tmp, 'dex')
        unaligned_apk = os.path.join(tmp, 'unaligned.apk')
        aligned_apk = os.path.join(tmp, 'aligned.apk')
        assets_dir = os.path.join(tmp, 'assets')
        os.makedirs(gen_java)
        os.makedirs(classes_dir)
        os.makedirs(dex_dir)
        os.makedirs(assets_dir)
        stage_assets(project_dir, assets_dir)

        # 1. Compile Android resources
        run_checked([tools['aapt2'], 'compile', '--dir', res_dir, '-o', res_zip])

        # Prepare manifest with explicit package attribute for standalone aapt2
        with open(manifest, 'r', encoding='utf-8') as mf:
            manifest_xml = mf.read()
        if 'package=' not in manifest_xml:
            manifest_xml = manifest_xml.replace(
                '<manifest ', '<manifest package="dev.spellboundfit" ', 1
            )
        linked_manifest = os.path.join(tmp, 'AndroidManifest.xml')
        with open(linked_manifest, 'w', encoding='utf-8') as mf:
            mf.write(manifest_xml)

        # 2. Link resources + manifest -> base APK + R.java
        run_checked([
            tools['aapt2'], 'link',
            '-I', tools['android_jar'],
            '--manifest', linked_manifest,
            '--java', gen_java,
            '-A', assets_dir,
            '--min-sdk-version', '26',
            '--target-sdk-version', '35',
            '--version-code', version_code,
            '--version-name', version_name,
            '-o', unaligned_apk,
            res_zip,
        ])

        # 3. Compile all Java sources + generated R.java
        java_sources = []
        for root_dir in (java_dir, gen_java):
            for dp, _, fns in os.walk(root_dir):
                for fn in fns:
                    if fn.endswith('.java'):
                        java_sources.append(os.path.join(dp, fn))
        run_checked([
            tools['javac'], '--release', '17',
            '-Xlint:all', '-Xlint:-deprecation', '-Werror',
            '-cp', tools['android_jar'],
            '-d', classes_dir,
        ] + java_sources)

        # 4. Convert .class files to Dalvik classes.dex via d8
        class_files = []
        for dp, _, fns in os.walk(classes_dir):
            for fn in fns:
                if fn.endswith('.class'):
                    class_files.append(os.path.join(dp, fn))
        run_checked([
            tools['d8'], '--min-api', '26',
            '--lib', tools['android_jar'],
            '--output', dex_dir,
        ] + class_files)

        # 5. Inject classes.dex into APK
        with zipfile.ZipFile(unaligned_apk, 'a', compression=zipfile.ZIP_DEFLATED) as zf:
            zf.write(os.path.join(dex_dir, 'classes.dex'), 'classes.dex')
            for source, name in libraries:
                zf.write(source, name)

        # 6. Zipalign + sign with apksigner
        run_checked([tools['zipalign'], '-f', '-p', '4', unaligned_apk, aligned_apk])
        # The password goes through the environment: arguments are visible to other users.
        signed_apk = os.path.join(tmp, 'signed.apk')
        run_checked([
            tools['apksigner'], 'sign',
            '--ks', keystore,
            '--ks-pass', f'env:{PASSWORD_ENV}',
            '--key-pass', f'env:{PASSWORD_ENV}',
            '--ks-key-alias', RELEASE_ALIAS if release else 'spellbounddebug',
            '--out', signed_apk,
            aligned_apk,
        ], env={**os.environ, PASSWORD_ENV: password})

        # 7. Verify signature & manifest metadata
        run_checked([tools['apksigner'], 'verify', '--verbose', signed_apk])
        badging = run_checked([tools['aapt2'], 'dump', 'badging', signed_apk])
        if release:
            check_release(tools, signed_apk, badging)
        shutil.copyfile(signed_apk, out_apk)
        return badging


def main() -> None:
    root = os.path.dirname(os.path.abspath(__file__))
    parser = argparse.ArgumentParser(description='Build a signed SpellboundFit APK')
    parser.add_argument('--sdk', default=os.environ.get('ANDROID_HOME', os.path.expanduser('~/Android/Sdk')))
    parser.add_argument('--release', action='store_true',
                        help=f'Sign with the release key; its password comes from {PASSWORD_ENV} or is asked for')
    parser.add_argument('--out', help='Default: build/android/SpellboundFit-debug.apk or SpellboundFit-<version>.apk')
    parser.add_argument('--native-only', action='store_true',
                        help='Write JNI libraries to --out instead of an APK')
    parser.add_argument('--face-font', action='store_true',
                        help='Write the shared bitmap font to the asset directory at --out')
    args = parser.parse_args()

    if args.out is None:
        name = f'SpellboundFit-{app_version(root)[1]}.apk' if args.release else 'SpellboundFit-debug.apk'
        args.out = os.path.join(root, '..', '..', 'build', 'android', name)

    if args.face_font:
        stage_face_font(root, args.out)
        return

    if args.native_only:
        build_nostr_libraries(root, args.sdk, args.out)
        build_speech_library(root, args.sdk, args.out)
        return

    badging = build_apk(root, args.out, args.sdk, args.release)
    print(f'BUILT AND VERIFIED: {os.path.abspath(args.out)}')
    for line in badging.splitlines()[:6]:
        print(' ', line)


if __name__ == '__main__':
    main()

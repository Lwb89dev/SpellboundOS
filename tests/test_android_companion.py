"""Compile all Android SpellboundFit Java sources against android.jar and verify
JVM unit tests plus live Java <-> C encrypted wire interoperability."""
import os
import re
import shutil
import subprocess
import tempfile
import unittest
import zipfile

from tests.test_companion_secure import C_SECURE_WATCH_SRC

ANDROID_JAR = os.path.join(os.environ.get('ANDROID_HOME', os.path.expanduser('~/Android/Sdk')), 'platforms', 'android-35', 'android.jar')


def generate_r_java(root: str, out_dir: str) -> str:
    """The app's texts are Android resources, so its code needs R.java: made here
    with aapt2 from res/ and the manifest, as build_apk.py does."""
    bt_root = os.path.join(os.path.dirname(os.path.dirname(os.path.dirname(ANDROID_JAR))), 'build-tools')
    aapt2 = os.path.join(bt_root, sorted(os.listdir(bt_root))[-1], 'aapt2')
    app = os.path.join(root, 'android', 'SpellboundFit', 'app', 'src', 'main')
    res_zip = os.path.join(out_dir, 'res.zip')
    subprocess.run([aapt2, 'compile', '--dir', os.path.join(app, 'res'), '-o', res_zip], check=True, capture_output=True)
    with open(os.path.join(app, 'AndroidManifest.xml'), encoding='utf-8') as f:
        manifest = f.read()
    if 'package=' not in manifest:
        manifest = manifest.replace('<manifest ', '<manifest package="dev.spellboundfit" ', 1)
    linked = os.path.join(out_dir, 'AndroidManifest.xml')
    with open(linked, 'w', encoding='utf-8') as f:
        f.write(manifest)
    gen = os.path.join(out_dir, 'gen')
    subprocess.run([aapt2, 'link', '-I', ANDROID_JAR, '--manifest', linked, '--java', gen,
                    '-o', os.path.join(out_dir, 'res.apk'), res_zip], check=True, capture_output=True)
    return os.path.join(gen, 'dev', 'spellboundfit', 'R.java')


class AndroidCompanionTest(unittest.TestCase):
    def test_compile_android_app_and_java_c_encrypted_interop(self):
        if shutil.which('javac') is None or shutil.which('java') is None:
            self.skipTest('JDK (javac/java) not available in PATH')
        if not os.path.exists(ANDROID_JAR):
            self.skipTest(f'Android SDK jar not found at {ANDROID_JAR}')

        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        java_main = os.path.join(root, 'android', 'SpellboundFit', 'app', 'src', 'main', 'java')
        java_test = os.path.join(root, 'android', 'SpellboundFit', 'app', 'src', 'test', 'java')

        sources = []
        for base in (java_main, java_test):
            for dirpath, _, filenames in os.walk(base):
                for fn in filenames:
                    if fn.endswith('.java'):
                        sources.append(os.path.join(dirpath, fn))
        self.assertGreaterEqual(len(sources), 6)

        with tempfile.TemporaryDirectory() as tmp:
            classes = os.path.join(tmp, 'classes')
            os.makedirs(classes)
            sources.append(generate_r_java(root, tmp))

            # 1. Compile ALL Android app + test classes against android-35/android.jar
            comp = subprocess.run(
                ['javac', '-Xlint:all', '-Xlint:-deprecation', '-Werror',
                 '-cp', ANDROID_JAR, '-d', classes] + sources,
                capture_output=True, text=True)
            self.assertEqual(comp.returncode, 0, comp.stderr)

            # 2. Run pure-JVM self-test (CRC32, RFC 8439 ChaCha20-Poly1305, Roadstr EN/IT)
            unit = subprocess.run(
                ['java', '-cp', classes, 'dev.spellboundfit.SpellboundFitSelfTest'],
                capture_output=True, text=True)
            self.assertEqual(unit.returncode, 0, unit.stdout + unit.stderr)
            self.assertIn('PASS: Android SpellboundFit Java', unit.stdout)

            # 3. Compile real C watch binary and run LIVE Java <-> C encrypted session!
            c_src = os.path.join(tmp, 'c_watch.c')
            c_bin = os.path.join(tmp, 'c_watch')
            with open(c_src, 'w', encoding='utf-8') as f:
                f.write(C_SECURE_WATCH_SRC)
            cc = subprocess.run(
                ['clang', '-std=c11', '-Wall', '-Wextra', '-Werror', '-O2',
                 '-fsanitize=address,undefined', '-fno-sanitize-recover=all',
                 '-I', os.path.join(root, 'kernel'), c_src, '-o', c_bin],
                capture_output=True, text=True)
            self.assertEqual(cc.returncode, 0, cc.stderr)

            # Wire Java phone <-> C watch bidirectionally through two OS pipes
            p_c2j_r, p_c2j_w = os.pipe()
            p_j2c_r, p_j2c_w = os.pipe()
            try:
                watch_proc = subprocess.Popen(
                    [c_bin], stdin=p_j2c_r, stdout=p_c2j_w, stderr=subprocess.PIPE
                )
                phone_proc = subprocess.Popen(
                    ['java', '-cp', classes, 'dev.spellboundfit.SpellboundFitSelfTest', '--interop'],
                    stdin=p_c2j_r, stdout=p_j2c_w, stderr=subprocess.PIPE
                )
                os.close(p_j2c_r)
                os.close(p_c2j_w)
                os.close(p_c2j_r)
                os.close(p_j2c_w)

                phone_err = phone_proc.stderr.read().decode('utf-8', 'replace')
                watch_err = watch_proc.stderr.read().decode('utf-8', 'replace')
                phone_rc = phone_proc.wait(timeout=10)
                watch_rc = watch_proc.wait(timeout=10)
                phone_proc.stderr.close()
                watch_proc.stderr.close()

                self.assertEqual(phone_rc, 0, f'Java phone failed ({phone_rc}): {phone_err}')
                self.assertEqual(watch_rc, 0, f'C watch failed ({watch_rc}): {watch_err}')
            finally:
                for fd in (p_c2j_r, p_c2j_w, p_j2c_r, p_j2c_w):
                    try:
                        os.close(fd)
                    except OSError:
                        pass

    def test_build_and_verify_signed_android_apk(self):
        if shutil.which('javac') is None or shutil.which('keytool') is None:
            self.skipTest('JDK (javac/keytool) not available in PATH')
        if not os.path.exists(ANDROID_JAR):
            self.skipTest(f'Android SDK jar not found at {ANDROID_JAR}')

        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        script = os.path.join(root, 'android', 'SpellboundFit', 'build_apk.py')
        with tempfile.TemporaryDirectory() as tmp:
            apk_path = os.path.join(tmp, 'SpellboundFit-debug.apk')
            res = subprocess.run(
                ['python3', script, '--out', apk_path],
                capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
            self.assertTrue(os.path.exists(apk_path))
            self.assertGreater(os.path.getsize(apk_path), 4000)
            self.assertIn("name='dev.spellboundfit'", res.stdout)
            self.assertIn("minSdkVersion:'26'", res.stdout)
            self.assertIn("targetSdkVersion:'35'", res.stdout)

            # The effects preview ships as local assets: the app's own page plus the
            # shared engine scripts staged from <repo>/fx (never a second copy in git).
            page_path = os.path.join(root, 'android', 'SpellboundFit', 'app', 'src', 'main',
                                     'assets', 'fx', 'effects.html')
            with open(page_path, encoding='utf-8') as f:
                page = f.read()
            referenced = re.findall(r'<script src="([^"]+)"', page)
            self.assertGreaterEqual(len(referenced), 4)
            with zipfile.ZipFile(apk_path) as apk:
                names = set(apk.namelist())
                self.assertIn('assets/fx/effects.html', names)
                for script in referenced:
                    self.assertIn('assets/fx/' + script, names, f'{script} missing from the APK')
                    with open(os.path.join(root, 'fx', script), 'rb') as src:
                        self.assertEqual(apk.read('assets/fx/' + script), src.read(),
                                         f'{script} must be the shared fx file')
            # Bunker uses phone-side networking, while the effects preview stays local.
            self.assertRegex(res.stdout, r"name='dev.spellboundfit' versionCode='5' versionName='0\.2\.0'")
            with zipfile.ZipFile(apk_path) as apk:
                self.assertEqual(len(apk.read('assets/face/font.bin')), 95 * 7)
                for abi in ('arm64-v8a', 'armeabi-v7a', 'x86_64', 'x86'):
                    self.assertIn(f'lib/{abi}/libspellbound_nostr.so', apk.namelist())
            activity = os.path.join(root, 'android', 'SpellboundFit', 'app', 'src', 'main',
                                    'java', 'dev', 'spellboundfit', 'MainActivity.java')
            with open(activity, encoding='utf-8') as file:
                self.assertIn('web.setBlockNetworkLoads(true)', file.read())

    def test_release_needs_its_own_key(self):
        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        script = os.path.join(root, 'android', 'SpellboundFit', 'build_apk.py')
        with tempfile.TemporaryDirectory() as tmp:
            out = os.path.join(tmp, 'release.apk')
            env = {k: v for k, v in os.environ.items() if not k.startswith('SPELLBOUNDFIT_')}
            missing = os.path.join(tmp, 'none.jks')
            empty = os.path.join(tmp, 'empty.jks')
            open(empty, 'wb').close()
            for keystore, message in ((missing, 'Release keystore not found'), (empty, 'needs its password')):
                res = subprocess.run(['python3', script, '--release', '--out', out], capture_output=True, text=True,
                                     stdin=subprocess.DEVNULL, env={**env, 'SPELLBOUNDFIT_KEYSTORE': keystore})
                if 'Missing' in res.stderr or 'Required tool' in res.stderr:
                    self.skipTest('Android SDK not available')
                self.assertNotEqual(res.returncode, 0)
                self.assertIn(message, res.stderr)
            self.assertEqual(sorted(os.listdir(tmp)), ['empty.jks'])

    def test_effects_page_runs_the_real_engine(self):
        node = shutil.which('node')
        if node is None:
            self.skipTest('node not available in PATH')
        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        res = subprocess.run([node, '--test', os.path.join(root, 'fx', 'test', 'page.test.js')],
                             capture_output=True, text=True)
        self.assertEqual(res.returncode, 0, res.stdout + res.stderr)


if __name__ == '__main__':
    unittest.main()

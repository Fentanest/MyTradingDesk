import base64
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('login', Path(__file__).resolve().parents[2] / 'scripts/toss-web-login.py')
login = importlib.util.module_from_spec(spec)
spec.loader.exec_module(login)

class Page:
    url = 'https://www.tossinvest.com/account'
    def evaluate(self, script): return 'fixture-browser'

class Context:
    def __init__(self): self.persistent = False
    def storage_state(self):
        return {'cookies': [{'name': 'SESSION', 'value': 'fixture-secret', 'domain': '.tossinvest.com', 'path': '/', 'secure': True, 'expires': 9999999999 if self.persistent else -1}],
                'origins': [{'origin': 'https://www.tossinvest.com', 'localStorage': [{'name': 'WTS-DEVICE-ID', 'value': 'fixture-device'}]}]}

class LoginTests(unittest.TestCase):
    def test_letter_first_rotation_second_approval(self):
        with tempfile.TemporaryDirectory() as run:
            path = Path(run) / 'qr.png'
            events = []
            def emit(message): events.append((message, path.read_bytes() if path.exists() else None))
            flow = login.LoginFlow(path, emit)
            class Response:
                url = 'https://wts-api.tossinvest.com/api/v2/login/wts/toss/qr'
                letter = '가'
                image = b'\x89PNG\r\n\x1a\nfirst'
                def json(self): return {'result': {'qrCode': 'data:image/png;base64,' + base64.b64encode(self.image).decode(), 'answerLetter': self.letter}}
            response = Response(); flow.response(response)
            self.assertEqual(events[0], ('확인 글자: 가', None))
            response.letter = '나'; response.image = b'\x89PNG\r\n\x1a\nrotated'; flow.response(response)
            self.assertTrue(events[2][0].endswith('나')); self.assertNotEqual(events[2][1], path.read_bytes())
            context = Context(); page = Page()
            self.assertIsNone(flow.capture(context, page, now=0))
            self.assertIn('2차 승인', events[-1][0])
            context.persistent = True
            self.assertTrue(flow.capture(context, page, now=0)['persistent'])
            self.assertNotIn('fixture-secret', str(events))

    def test_atomic_preservation_permissions_symlink_and_partial_write(self):
        with tempfile.TemporaryDirectory() as run:
            path = Path(run) / 'toss-web-session'
            login.save_session(path, {'value': 'old-fixture'})
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            original = path.read_bytes()
            real_write = os.write
            calls = []
            def short_write(fd, data):
                calls.append(1)
                if len(calls) > 1: raise OSError('synthetic interrupted write')
                return real_write(fd, data[:2])
            with patch('os.write', side_effect=short_write), self.assertRaises(OSError):
                login.save_session(path, {'value': 'new-fixture'})
            self.assertEqual(path.read_bytes(), original)
            self.assertEqual(list(Path(run).iterdir()), [path])
            path.chmod(0o644)
            with self.assertRaises(SystemExit): login.save_session(path, {})
            path.unlink(); path.symlink_to(Path(run) / 'missing')
            with self.assertRaises(SystemExit): login.save_session(path, {})

    def test_waits_for_persistent_approval_without_network(self):
        context = Context(); page = Page(); waits = []
        def wait(_): waits.append(1); context.persistent = len(waits) == 2
        page.wait_for_timeout = wait
        flow = login.LoginFlow(Path('unused'), lambda _: None)
        payload = login.wait_for_login(context, page, flow, timeout=2)
        self.assertEqual(len(waits), 2)
        self.assertTrue(payload['persistent'])

    def test_failure_reasons_are_fixed_and_secret_free(self):
        for code, phrase in [("playwright_missing", "Playwright 미설치"), ("browser_missing", "Chromium 미설치"), ("qr_not_found", "QR 버튼 미발견"), ("login_timeout", "시간 초과"), ("second_approval_missing", "2차 승인 없음")]:
            self.assertIn(phrase, login.failure_message(login.LoginFailure(code)))
        for error in [RuntimeError("private-cookie"), PermissionError("private-path"), TimeoutError("private-token")]:
            self.assertNotIn("private-", login.failure_message(error))
        for first in [False, True]:
            flow = login.LoginFlow(Path("unused"), lambda _: None)
            flow.first_approval = first
            with self.assertRaises(login.LoginFailure) as caught:
                login.wait_for_login(Context(), Page(), flow, timeout=0)
            self.assertEqual(str(caught.exception), "second_approval_missing" if first else "login_timeout")

if __name__ == '__main__': unittest.main()

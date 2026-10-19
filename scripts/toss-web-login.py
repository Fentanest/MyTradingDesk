#!/usr/bin/env python3
"""Operator-only QR import. No storage-state export, session logging, or API renewal.

TOSSWEB: two phone approvals, rotating QR, startup-only owner secret. Browser
profiles live in a private disposable directory beside the project (never /tmp).
"""
import argparse
import base64
import importlib.util
import json
import os
from pathlib import Path
import re
import signal
import tempfile
import time
from urllib.parse import urlparse

COOKIE_NAMES = {"SESSION", "XSRF-TOKEN", "UTK", "LTK", "FTK", "browserSessionId", "DEVICE_INFO"}
QR_PATHS = {"/api/v2/login/wts/toss/qr", "/api/v2/login/wts/toss/status"}


class LoginFailure(Exception):
    """A fixed, secret-free reason code, never upstream exception text."""


FAILURE_LABELS = {
    "playwright_missing": "Playwright 미설치: requirements-toss-web-login.txt를 설치하세요.",
    "browser_missing": "Playwright Chromium 미설치: python3 -m playwright install chromium을 실행하세요.",
    "qr_not_found": "QR 버튼 미발견: 로그인 화면의 QR 버튼을 확인하세요.",
    "login_timeout": "로그인 시간 초과: QR을 다시 스캔하고 1차 승인을 완료하세요.",
    "second_approval_missing": "2차 승인 없음: 휴대폰에서 ‘이 기기 로그인 유지’를 승인하세요.",
}


def failure_message(error):
    if isinstance(error, LoginFailure):
        reason = FAILURE_LABELS.get(str(error), "로그인 처리 실패")
    elif isinstance(error, KeyboardInterrupt):
        reason = "사용자가 로그인을 중단했습니다."
    elif isinstance(error, PermissionError):
        reason = "세션 파일 접근 권한 오류: 실행 사용자와 디렉터리 권한을 확인하세요."
    elif isinstance(error, TimeoutError) or type(error).__name__ == "TimeoutError":
        reason = "브라우저 응답 시간 초과: 연결 상태를 확인하세요."
    elif isinstance(error, (ValueError, OSError, SystemExit)):
        reason = "로그인/세션 저장 실패: 경로·소유자·권한을 확인하세요."
    else:
        reason = "브라우저 로그인 실패: 브라우저 실행 환경을 확인하세요."
    return reason + " 기존 세션 파일은 유지됩니다."


def private_directory(path):
    path = Path(os.path.abspath(path))
    for part in [*reversed(path.parents), path]:
        if part.is_symlink():
            raise ValueError("symlink directory refused")
    path.mkdir(parents=True, exist_ok=True, mode=0o700)
    info = path.stat()
    if info.st_uid != os.getuid() or info.st_mode & 0o022:
        raise ValueError("directory ownership or write permissions refused")
    return path


def save_session(path, payload):
    """Reuse the materializer's short-write-safe fsync + atomic replacement."""
    private_directory(path.parent)
    if path.exists() and path.lstat().st_uid != os.getuid():
        raise ValueError("credential ownership refused")
    spec = importlib.util.spec_from_file_location("owner_secrets", Path(__file__).with_name("materialize-owner-secret-files.py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    module.atomic_write_secret(path, json.dumps(payload, ensure_ascii=False))
    fd = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


class LoginFlow:
    def __init__(self, qr_path, emit=None):
        self.qr_path = qr_path
        self.emit = emit or (lambda message: print(message, flush=True))
        self.qr = None
        self.letter = None
        self.first_approval = False

    def response(self, response):
        url = urlparse(response.url)
        if url.scheme != "https" or url.netloc != "wts-api.tossinvest.com" or url.path not in QR_PATHS:
            return
        try:
            result = response.json().get("result", {})
            qr, letter = result.get("qrCode"), result.get("answerLetter")
            if isinstance(letter, str) and letter and (letter != self.letter or isinstance(qr, str) and qr != self.qr):
                # Must precede image decoding/writing; flush before any other work.
                self.emit(f"확인 글자: {letter}")
                self.letter = letter
            if isinstance(qr, str) and qr != self.qr and qr.startswith("data:image/png;base64,"):
                data = base64.b64decode(qr.split(",", 1)[1], validate=True)
                if len(data) > 1_000_000 or not data.startswith(b"\x89PNG\r\n\x1a\n"):
                    return
                fd = os.open(self.qr_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
                with os.fdopen(fd, "wb") as image:
                    image.write(data)
                self.qr = qr
                self.emit(f"새 QR 이미지: {self.qr_path} (회전 시 이 파일을 다시 여세요)")
        except Exception:
            # Never print response/exception bodies: they may carry auth material.
            return

    def capture(self, context, page, now=None):
        now = time.time() if now is None else now
        state = context.storage_state()  # memory only
        cookies = [c for c in state.get("cookies", []) if c.get("domain", "").lstrip(".") in
                   {"tossinvest.com", "www.tossinvest.com", "wts-api.tossinvest.com", "wts-cert-api.tossinvest.com"}
                   and c.get("name") in COOKIE_NAMES and c.get("secure")]
        local = {v["name"]: v["value"] for origin in state.get("origins", [])
                 if origin.get("origin") == "https://www.tossinvest.com" for v in origin.get("localStorage", [])}
        sessions = [c for c in cookies if c["name"] == "SESSION" and c.get("value")]
        if not sessions or not local.get("WTS-DEVICE-ID") or "signin" in page.url:
            return None
        if not self.first_approval:
            self.emit("1차 승인 확인. 휴대폰에서 '이 기기 로그인 유지'를 2차 승인해 주세요.")
            self.first_approval = True
        if not all(c.get("expires", -1) > now + 7 * 86400 for c in sessions):
            return None
        # Keep original domain/path scoping; the gateway independently checks it.
        return {"version": 1, "cookies": cookies, "device_id": local["WTS-DEVICE-ID"],
                "user_agent": page.evaluate("navigator.userAgent"), "browser_tab_id": local.get("qr-tabId", ""), "persistent": True}


def wait_for_login(context, page, flow, timeout=600):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        payload = flow.capture(context, page)
        if payload is not None:
            return payload
        page.wait_for_timeout(250)
    raise LoginFailure("second_approval_missing" if flow.first_approval else "login_timeout")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--headless", action="store_true")
    parser.add_argument("--timeout", type=int, default=600)
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    target = root / "data/secrets/api-gateway/toss-web-session"
    runtime = private_directory(root / ".toss-web-login")
    signal.signal(signal.SIGTERM, lambda *_: (_ for _ in ()).throw(KeyboardInterrupt()))
    os.umask(0o077)
    # Playwright's own temporary artifacts/profile must obey the same boundary.
    with tempfile.TemporaryDirectory(dir=runtime, prefix="login-") as run:
        os.environ["TMPDIR"] = run
        tempfile.tempdir = run
        try:
            from playwright.sync_api import sync_playwright, TimeoutError as PlaywrightTimeout, Error as PlaywrightError
        except ModuleNotFoundError:
            raise LoginFailure("playwright_missing") from None
        with sync_playwright() as playwright:
            try:
                browser = playwright.chromium.launch(headless=args.headless)
            except PlaywrightError as error:
                if "Executable doesn't exist" in str(error):
                    raise LoginFailure("browser_missing") from None
                raise
            try:
                context = browser.new_context()
                page = context.new_page()
                flow = LoginFlow(Path(run) / "qr.png")
                page.on("response", flow.response)
                page.goto("https://www.tossinvest.com/account", wait_until="domcontentloaded")
                try:
                    page.get_by_role("button", name=re.compile("QR")).first.click(timeout=10000)
                except PlaywrightTimeout:
                    raise LoginFailure("qr_not_found") from None
                payload = wait_for_login(context, page, flow, args.timeout)
                save_session(target, payload)
                print("persistent SESSION 저장 완료. 게이트웨이 재생성 후 반영됩니다.", flush=True)
            finally:
                browser.close()


if __name__ == "__main__":
    try:
        main()
    except (Exception, KeyboardInterrupt, SystemExit) as error:
        if isinstance(error, SystemExit) and error.code == 0:
            raise
        print(failure_message(error), flush=True)
        raise SystemExit(1) from None

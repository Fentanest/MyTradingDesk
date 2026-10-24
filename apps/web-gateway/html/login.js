/*
 * AUTH-04 로그인 화면 동작.
 *
 * - 진입 시 GET /auth/status 를 먼저 부른다(남은 무효 쿠키는 서버가 지운다).
 *   이미 로그인 상태면 바로 복귀 경로로, 설정이 없으면 설정 안내만 보인다.
 * - 제출은 POST /auth/login 한 번(JSON password 한 필드, X-WTS-Request: 1).
 *   자동 재시도는 없다. 성공 뒤 쿠키는 브라우저가 관리하며 스크립트는 저장하지 않는다.
 * - 복귀 경로(next)는 같은 origin 의 상대 경로만 허용한다.
 * - 다른 탭에는 비밀 없는 이벤트 이름만 BroadcastChannel 로 알린다.
 */
(function () {
  "use strict";

  var form = document.getElementById("form");
  var input = document.getElementById("password");
  var button = document.getElementById("submit");
  var notice = document.getElementById("notice");
  var setup = document.getElementById("setup");
  var root = document.querySelector(".ds-root");
  var retryTimer = null;
  var channel = null;

  try {
    if (window.localStorage.getItem("ds-theme") === "dark") root.setAttribute("data-theme", "dark");
  } catch (error) {
    // 테마 저장소를 못 읽어도 밝은 테마로 동작한다.
  }

  function safeNext(value) {
    if (!value || value.length > 512) return "/";
    if (value.charAt(0) !== "/" || value.charAt(1) === "/") return "/";
    if (/[\u0000-\u001f\u007f\\]/.test(value)) return "/";
    if (/^\/login(?:[/?#]|$)/.test(value)) return "/";
    return value;
  }

  var next = safeNext(new URLSearchParams(window.location.search).get("next"));

  function show(text) {
    notice.textContent = text;
    notice.hidden = !text;
  }

  function setBusy(busy) {
    button.disabled = busy;
    input.disabled = busy;
  }

  function go() {
    window.location.replace(next);
  }

  function readStatus() {
    return fetch("/auth/status", { method: "GET", cache: "no-store", credentials: "same-origin" }).then(function (response) {
      // 형식이 틀린 쿠키는 서버가 지우고 401 을 준다. 지금은 로그인 전 상태다.
      if (response.status === 401) return { configured: true, authenticated: false };
      if (!response.ok) throw new Error("status");
      return response.json();
    });
  }

  function showSetup() {
    form.hidden = true;
    setup.hidden = false;
    show("운영자 비밀 설정이 필요합니다");
  }

  function showForm(text) {
    setup.hidden = true;
    form.hidden = false;
    setBusy(false);
    show(text || "");
    input.focus();
  }

  function init() {
    readStatus().then(function (state) {
      if (state && state.authenticated === true) {
        go();
      } else if (state && state.configured === false) {
        showSetup();
      } else {
        showForm("");
      }
    }, function () {
      showForm("잠시 후 다시 시도하세요");
    });
  }

  function confirmLogin() {
    // 쿠키가 실제로 저장됐는지 서버로 확인한다(HTTPS 가 아니면 Secure 쿠키가 버려진다).
    return readStatus().then(function (state) {
      if (state && state.authenticated === true) {
        try {
          if (channel) channel.postMessage({ type: "login" });
        } catch (error) {
          // 다른 탭은 focus 때 status 로 다시 확인한다.
        }
        go();
        return;
      }
      showForm("로그인을 유지하지 못했습니다 · HTTPS 주소로 접속하세요");
    }, function () {
      showForm("잠시 후 다시 시도하세요");
    });
  }

  function rateLimited(response) {
    var seconds = parseInt(response.headers.get("Retry-After") || "", 10);
    if (!(seconds > 0)) {
      showForm("잠시 후 다시 시도하세요");
      return;
    }
    show(seconds + "초 후 다시 시도하세요");
    if (retryTimer !== null) window.clearTimeout(retryTimer);
    retryTimer = window.setTimeout(function () {
      retryTimer = null;
      showForm("");
    }, Math.min(seconds, 3600) * 1000);
  }

  function failed(response, payload) {
    var code = payload && typeof payload.code === "string" ? payload.code : "";
    if (response.status === 429) {
      rateLimited(response);
    } else if (response.status === 401 && code === "session_required") {
      // 이전 세션 쿠키가 남아 있던 경우다. 응답이 그 쿠키를 지웠다.
      showForm("다시 시도하세요");
    } else if (response.status === 401 || response.status === 400 || response.status === 413) {
      showForm("입력값을 확인하세요");
    } else if (response.status === 403) {
      showForm("접속 주소가 설정과 다릅니다");
    } else if (response.status === 409) {
      showForm("로그인 세션 수가 한도에 도달했습니다 · 다른 기기에서 로그아웃하세요");
    } else if (response.status === 503) {
      readStatus().then(function (state) {
        if (state && state.configured === false) showSetup();
        else showForm("잠시 후 다시 시도하세요");
      }, function () {
        showForm("잠시 후 다시 시도하세요");
      });
    } else {
      showForm("잠시 후 다시 시도하세요");
    }
  }

  form.addEventListener("submit", function (event) {
    event.preventDefault();
    if (button.disabled) return;
    var password = input.value;
    if (!password) {
      show("입력값을 확인하세요");
      input.focus();
      return;
    }
    // 입력값은 제출 즉시 화면·변수에서 지운다.
    input.value = "";
    var body = JSON.stringify({ password: password });
    password = null;
    setBusy(true);
    show("");
    fetch("/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-WTS-Request": "1" },
      body: body,
      cache: "no-store",
      credentials: "same-origin",
    }).then(function (response) {
      body = null;
      if (response.ok) return confirmLogin();
      return response.json().catch(function () { return null; }).then(function (payload) {
        failed(response, payload);
      });
    }, function () {
      body = null;
      showForm("잠시 후 다시 시도하세요");
    });
  });

  try {
    channel = new BroadcastChannel("wts-session");
    channel.onmessage = function () {
      readStatus().then(function (state) {
        if (state && state.authenticated === true) go();
      }, function () {});
    };
  } catch (error) {
    channel = null;
  }

  window.addEventListener("pageshow", function (event) {
    if (event.persisted) init();
  });

  init();
})();

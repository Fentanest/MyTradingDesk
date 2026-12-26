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

  (function applyInitialTheme() {
    var theme = "light";
    try {
      if (window.localStorage.getItem("ds-theme") === "dark") theme = "dark";
    } catch (error) {
      // 테마 저장소를 못 읽어도 밝은 테마로 동작한다.
    }
    if (root) root.setAttribute("data-theme", theme);
    if (document.documentElement) {
      document.documentElement.setAttribute("data-theme", theme);
      if (document.documentElement.style) {
        document.documentElement.style.colorScheme = theme;
      }
    }
  })();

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

  // 서버 상태 한 번 읽기. 형식이 틀린 쿠키는 서버가 지우고 401 을 준다 — 그때는 {unauthorized:true}.
  function readStatus() {
    return fetch("/auth/status", { method: "GET", cache: "no-store", credentials: "same-origin" }).then(function (response) {
      if (response.status === 401) return { unauthorized: true };
      if (!response.ok) throw new Error("status");
      return response.json();
    });
  }

  // 401 이면 서버가 낡은 쿠키를 정리한 뒤이므로 정확히 1회만 다시 읽는다. 다시 401 이면 미확인이다.
  function readStatusRetry() {
    return readStatus().then(function (state) {
      if (!state || state.unauthorized !== true) return state;
      return readStatus().then(function (again) {
        if (!again || again.unauthorized === true) throw new Error("status");
        return again;
      });
    });
  }

  var LAN_RISKS = [
    "같은 망의 공격자가 비밀번호와 세션을 가로챌 수 있습니다. 로그인 비밀번호는 운영자 비밀입니다. 유출되면 재설정 전까지 전체 권한을 빼앗길 수 있습니다.",
    "공격자가 화면 코드를 바꾸면 운영자 확인과 실주문 확인을 통과시켜 실주문을 넣거나 바꿀 수 있습니다.",
    "같은 IP의 다른 포트 서비스에도 세션 쿠키가 전달될 수 있습니다.",
    "HTTP에서는 브라우저 암호 기능·자동 복사·데스크톱 알림이 제한될 수 있습니다.",
    "인증 끄기(WTS_AUTH_DISABLED=true)는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM(1:1 NAT 포함)에서는 금지입니다."
  ];

  var verifiedState = null;
  var modeBox = document.getElementById("access-mode");
  var modeBadge = document.getElementById("access-mode-badge");
  var modeSummary = document.getElementById("access-mode-summary");
  var modeRisks = document.getElementById("access-risk-details");

  function showMode(title, summary, risks) {
    modeBadge.textContent = title;
    modeSummary.textContent = summary;
    modeRisks.textContent = "";
    (risks || []).forEach(function (text) {
      var li = document.createElement("li");
      li.textContent = text;
      modeRisks.appendChild(li);
    });
    modeRisks.hidden = !(risks && risks.length);
    modeBox.hidden = false;
  }

  function lockForm() {
    input.value = "";
    form.hidden = true;
    button.disabled = true;
    input.disabled = true;
  }

  // 접속 주소(origin·프로토콜)가 서버 설정과 맞는 정상 상태인지.
  function addressMatches(state) {
    if (!state || typeof state.public_origin !== "string" || state.public_origin !== window.location.origin) return false;
    if (state.access_mode === "domain") return window.location.protocol === "https:";
    if (state.access_mode === "lan") return window.location.protocol === "http:";
    return false;
  }

  function showSetup() {
    verifiedState = null;
    lockForm();
    showMode("접속 설정 필요", "", null);
    setup.hidden = false;
    show("운영자 비밀 설정이 필요합니다");
  }

  function showAddressCheck() {
    verifiedState = null;
    lockForm();
    setup.hidden = true;
    showMode("접속 주소 확인 필요", "", null);
    show("접속 주소가 설정과 다릅니다");
  }

  function showForm(text) {
    setup.hidden = true;
    form.hidden = false;
    setBusy(false);
    show(text || "");
    input.focus();
  }

  function showLocked(text) {
    verifiedState = null;
    lockForm();
    show(text);
  }

  // 상태를 읽어 게이트를 평가한다. 정상일 때만 입력을 연다.
  function applyState(state, text) {
    if (!state || state.configured !== true || (state.access_mode !== "lan" && state.access_mode !== "domain")) {
      showSetup();
      return false;
    }
    if (!addressMatches(state)) {
      showAddressCheck();
      return false;
    }
    verifiedState = state;
    if (state.access_mode === "domain") {
      showMode("도메인 모드 · HTTPS", "브라우저와 프록시 사이 연결이 암호화됩니다.", null);
    } else {
      showMode("LAN 모드 · 암호화되지 않은 연결", "비밀번호·세션·화면 데이터가 평문으로 전송됩니다.", LAN_RISKS);
    }
    showForm(text);
    return true;
  }

  function init() {
    readStatusRetry().then(function (state) {
      if (state && state.authenticated === true) {
        go();
      } else {
        applyState(state, "");
      }
    }, function () {
      showLocked("잠시 후 다시 시도하세요");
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
      var mode = verifiedState && verifiedState.access_mode;
      showForm(mode === "domain"
        ? "로그인을 유지하지 못했습니다 · HTTPS 주소로 접속하세요"
        : "로그인을 유지하지 못했습니다 · 접속 주소와 쿠키 설정을 확인하세요");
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
      showAddressCheck();
    } else if (response.status === 503) {
      readStatus().then(function (state) {
        if (!state || state.configured !== true) showSetup();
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
    // 제출 직전에도 접속 주소가 확인된 상태와 같은지 본다. 다르면 비밀번호를 지우고 보내지 않는다.
    if (!verifiedState || !addressMatches(verifiedState)) {
      showAddressCheck();
      return;
    }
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

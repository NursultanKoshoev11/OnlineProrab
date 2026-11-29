(() => {
  const returnParams = new URLSearchParams(window.location.search);
  // Always the production API: a same-origin staging route let production
  // tokens reach a less-hardened backend.
  const apiBase = "https://api.stroy.com.kg";
  const tokenKey = "stroy.billing.session";
  const elements = {
    notice: document.querySelector("#notice"),
    loginPanel: document.querySelector("#login-panel"),
    phoneForm: document.querySelector("#phone-form"),
    codeForm: document.querySelector("#code-form"),
    phone: document.querySelector("#phone"),
    code: document.querySelector("#code"),
    changePhone: document.querySelector("#change-phone"),
    resendCode: document.querySelector("#resend-code"),
    accountPanel: document.querySelector("#account-panel"),
    accountTitle: document.querySelector("#account-title"),
    currentSubscription: document.querySelector("#current-subscription"),
    plans: document.querySelector("#plans"),
    checkoutPrice: document.querySelector("#checkout-price"),
    payButton: document.querySelector("#pay-button"),
    logout: document.querySelector("#logout"),
    billingNavCurrent: document.querySelector("#billing-nav-current"),
    billingNavCurrentMobile: document.querySelector("#billing-nav-current-mobile"),
    menuButton: document.querySelector(".menu-button"),
    mobileNav: document.querySelector("#mobile-nav"),
    yearlyPeriod: document.querySelector('input[name="period"][value="year"]'),
  };

  let selectedPlan = "standard";
  let billingPeriod = "month";
  let plans = [];
  const refreshTokenKey = "stroy.billing.refresh";
  let accessToken = sessionStorage.getItem(tokenKey) || "";
  let refreshToken = sessionStorage.getItem(refreshTokenKey) || "";
  let pollingTimer = null;
  let resendTimer = null;
  let activeCheckoutID = sessionStorage.getItem("stroy.billing.order_id") || "";
  let checkoutAllowed = true;

  function updateNavigationTargets() {
    const destination = accessToken ? "#account-panel" : "#login-panel";
    if (elements.billingNavCurrent) elements.billingNavCurrent.href = destination;
    if (elements.billingNavCurrentMobile) elements.billingNavCurrentMobile.href = destination;
  }

  function setMobileMenuOpen(open) {
    if (!elements.mobileNav || !elements.menuButton) return;
    elements.mobileNav.hidden = !open;
    elements.menuButton.setAttribute("aria-expanded", String(open));
    elements.menuButton.setAttribute("aria-label", open ? "Закрыть меню" : "Открыть меню");
  }

  elements.menuButton?.addEventListener("click", () => {
    setMobileMenuOpen(elements.mobileNav.hidden);
  });
  elements.mobileNav?.addEventListener("click", (event) => {
    if (event.target instanceof Element && event.target.closest("a")) {
      setMobileMenuOpen(false);
    }
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") setMobileMenuOpen(false);
  });
  updateNavigationTargets();

  function showNotice(message, kind = "info") {
    elements.notice.textContent = message;
    elements.notice.dataset.kind = kind;
    elements.notice.hidden = !message;
  }

  async function request(path, options = {}) {
    const headers = new Headers(options.headers || {});
    headers.set("Accept", "application/json");
    if (options.body) headers.set("Content-Type", "application/json");
    if (accessToken) headers.set("Authorization", `Bearer ${accessToken}`);
    const controller = new AbortController();
    const timeout = window.setTimeout(() => controller.abort(), 15000);
    let response;
    try {
      response = await fetch(`${apiBase}${path}`, {
        ...options,
        headers,
        credentials: "omit",
        redirect: "error",
        signal: controller.signal,
      });
    } catch (error) {
      if (error?.name === "AbortError") {
        throw new Error("Сервис отвечает слишком долго. Проверьте соединение и попробуйте ещё раз.");
      }
      throw new Error("Не удалось связаться с STROY. Проверьте соединение и попробуйте ещё раз.");
    } finally {
      window.clearTimeout(timeout);
    }
    const payload = await response.json().catch(() => ({}));
    if (!response.ok) {
      if (response.status === 401) clearSession();
      throw new Error(payload.error || "Не удалось связаться с STROY. Попробуйте ещё раз.");
    }
    return payload;
  }

  function clearSession() {
    accessToken = "";
    refreshToken = "";
    sessionStorage.removeItem(refreshTokenKey);
    updateNavigationTargets();
    checkoutAllowed = true;
    if (elements.yearlyPeriod) {
      elements.yearlyPeriod.closest("label")?.removeAttribute("hidden");
      elements.yearlyPeriod.checked = false;
    }
    billingPeriod = "month";
    sessionStorage.removeItem(tokenKey);
    elements.accountPanel.hidden = true;
    elements.loginPanel.hidden = false;
    elements.phoneForm.hidden = false;
    elements.codeForm.hidden = true;
    elements.phone.disabled = false;
    elements.code.value = "";
    stopResendCooldown();
    elements.payButton.hidden = false;
    sessionStorage.removeItem("stroy.billing.order_id");
    activeCheckoutID = "";
    if (pollingTimer) window.clearTimeout(pollingTimer);
  }

  function formatMoney(value) {
    return `${new Intl.NumberFormat("ru-RU").format(value)} сом`;
  }

  function periodName(value) {
    return value === "year" ? "за год" : "за месяц";
  }

  function stopResendCooldown() {
    if (resendTimer) window.clearInterval(resendTimer);
    resendTimer = null;
    if (elements.resendCode) {
      elements.resendCode.disabled = false;
      elements.resendCode.textContent = "Повторить отправку";
    }
  }

  function startResendCooldown(seconds = 45) {
    stopResendCooldown();
    const endsAt = Date.now() + seconds * 1000;
    const update = () => {
      const remaining = Math.max(0, Math.ceil((endsAt - Date.now()) / 1000));
      if (!elements.resendCode) return;
      if (remaining === 0) {
        stopResendCooldown();
        return;
      }
      elements.resendCode.disabled = true;
      elements.resendCode.textContent = `Повторить через ${remaining} с`;
    };
    update();
    resendTimer = window.setInterval(update, 1000);
  }

  async function sendCode({ resend = false } = {}) {
    const phone = elements.phone.value.trim();
    if (!phone) {
      elements.phone.reportValidity();
      return;
    }
    const button = resend
      ? elements.resendCode
      : elements.phoneForm.querySelector("button[type=submit]");
    button.disabled = true;
    showNotice(resend ? "Отправляем новый код…" : "Отправляем код…");
    try {
      const result = await request("/api/v1/auth/sms/request", {
        method: "POST",
        body: JSON.stringify({ phone }),
      });
      elements.phone.disabled = true;
      elements.phoneForm.hidden = true;
      elements.codeForm.hidden = false;
      elements.code.focus();
      startResendCooldown(45);
      showNotice(
        result.dev_code
          ? `Локальный код: ${result.dev_code}`
          : "Код отправлен. Он действует 5 минут.",
      );
    } catch (error) {
      if (resend) {
        button.disabled = false;
        button.textContent = "Повторить отправку";
      }
      showNotice(error.message, "error");
    } finally {
      if (!resend) button.disabled = false;
    }
  }

  async function requestCode(event) {
    event.preventDefault();
    await sendCode();
  }

  async function verifyCode(event) {
    event.preventDefault();
    const button = elements.codeForm.querySelector("button[type=submit]");
    button.disabled = true;
    showNotice("Проверяем код…");
    try {
      const result = await request("/api/v1/auth/sms/verify", {
        method: "POST",
        body: JSON.stringify({ phone: elements.phone.value.trim(), code: elements.code.value.trim() }),
      });
      const bootstrapToken = result.access_token || "";
      if (!bootstrapToken) throw new Error("Сервер не выдал токен входа. Попробуйте ещё раз.");
      // /auth/sms/verify returns a short-lived single-use bootstrap token that
      // the API accepts only on POST /auth/session; exchange it for a session.
      accessToken = bootstrapToken;
      const session = await request("/api/v1/auth/session", {
        method: "POST",
        body: JSON.stringify({ device_name: "STROY web billing" }),
      });
      accessToken = session.access_token || "";
      refreshToken = session.refresh_token || "";
      if (!accessToken || !refreshToken) {
        clearSession();
        throw new Error("Сервер не выдал токен входа. Попробуйте ещё раз.");
      }
      sessionStorage.setItem(tokenKey, accessToken);
      sessionStorage.setItem(refreshTokenKey, refreshToken);
      updateNavigationTargets();
      stopResendCooldown();
      await loadAccount();
    } catch (error) {
      showNotice(error.message, "error");
    } finally {
      button.disabled = false;
    }
  }

  async function loadAccount() {
    try {
      const [subscription, response] = await Promise.all([
        request("/api/v1/subscriptions/status"),
        request("/api/v1/subscriptions/plans"),
      ]);
      const sandboxTestMode = response.sandbox_test_mode === true;
      checkoutAllowed = response.checkout_allowed !== false;
      plans = Array.isArray(response.plans) ? response.plans.filter((plan) => plan.id !== "trial") : [];
      elements.loginPanel.hidden = true;
      elements.accountPanel.hidden = false;
      elements.accountTitle.textContent = `Аккаунт ${elements.phone.value.trim()}`;
      const endsAt = subscription.ends_at
        ? new Intl.DateTimeFormat("ru-RU", { dateStyle: "long" }).format(new Date(subscription.ends_at))
        : "";
      // An expired plan used to be shown as the current one with a date in the
      // past; say plainly that it has ended.
      const expired =
        subscription.status === "expired" ||
        subscription.status === "canceled" ||
        subscription.status === "past_due";
      elements.currentSubscription.textContent = expired
        ? `Тариф ${planName(subscription.plan)} не активен` +
          (endsAt ? `: закончился ${endsAt}.` : ".")
        : `Текущий тариф: ${planName(subscription.plan)}. ` +
          (endsAt ? `Действует до ${endsAt}.` : "");
      if (sandboxTestMode && checkoutAllowed && elements.yearlyPeriod) {
        billingPeriod = "month";
        elements.yearlyPeriod.checked = false;
        elements.yearlyPeriod.closest("label")?.setAttribute("hidden", "");
      }
      renderPlans();
      showNotice(sandboxTestMode
        ? checkoutAllowed
          ? `Тестовая оплата Sandbox: ${formatMoney(response.sandbox_test_price_kgs)} за месяц.`
          : "Тестовая оплата временно доступна только назначенному тестовому аккаунту."
        : "Вход выполнен. Выберите тариф и период оплаты.", sandboxTestMode && !checkoutAllowed ? "error" : "info");
      await restoreCheckoutFromReturn();
    } catch (error) {
      showNotice(error.message, "error");
    }
  }

  function planName(id) {
    return plans.find((plan) => plan.id === id)?.name || (id === "trial" ? "Пробный период" : id);
  }

  function planPrice(plan) {
    return billingPeriod === "year" ? plan.annual_price_kgs : plan.price_kgs;
  }

  function renderPlans() {
    elements.plans.replaceChildren();
    for (const plan of plans) {
      const card = document.createElement("button");
      card.type = "button";
      card.className = "plan-card";
      card.setAttribute("aria-pressed", String(plan.id === selectedPlan));
      const title = document.createElement("strong");
      title.textContent = plan.name;
      const details = document.createElement("span");
      details.className = "plan-details";
      details.textContent = `До ${plan.max_projects} объектов · до ${plan.max_invited_members} участников на объект`;
      const price = document.createElement("span");
      price.className = "plan-price";
      price.textContent = `${formatMoney(planPrice(plan))} / ${billingPeriod === "year" ? "год" : "мес."}`;
      card.append(title, details, price);
      if (billingPeriod === "year" && plan.annual_discount_percent > 0) {
        const discount = document.createElement("span");
        discount.className = "plan-discount";
        discount.textContent = `Скидка ${plan.annual_discount_percent}%`;
        card.append(discount);
      }
      card.addEventListener("click", () => {
        selectedPlan = plan.id;
        renderPlans();
      });
      elements.plans.append(card);
    }
    const selected = plans.find((plan) => plan.id === selectedPlan);
    elements.checkoutPrice.textContent = selected ? formatMoney(planPrice(selected)) : "—";
    elements.payButton.disabled = !selected || !checkoutAllowed;
  }

  async function startCheckout() {
    const selected = plans.find((plan) => plan.id === selectedPlan);
    if (!selected || !checkoutAllowed) return;
    elements.payButton.disabled = true;
    showNotice("Готовим защищённый счёт O!Dengi…");
    try {
      const checkout = await request("/api/v1/subscriptions/checkout", {
        method: "POST",
        body: JSON.stringify({
          plan_id: selectedPlan,
          billing_period: billingPeriod,
          idempotency_key: createIdempotencyKey(),
        }),
      });
      if (!isValidBankURL(checkout.payment_url)) {
        throw new Error("Банк вернул некорректную ссылку для оплаты.");
      }
      activeCheckoutID = checkout.order_id || "";
      if (activeCheckoutID) sessionStorage.setItem("stroy.billing.order_id", activeCheckoutID);
      if (isMobileBrowser() && isValidBankAppURL(checkout.app_link)) {
        showNotice("Перенаправляем в O!Bank…");
        window.location.assign(checkout.app_link);
        return;
      }
      window.location.assign(checkout.payment_url);
    } catch (error) {
      showNotice(error.message, "error");
      elements.payButton.disabled = false;
    }
  }

  async function restoreCheckoutFromReturn() {
    const params = new URLSearchParams(window.location.search);
    const orderID = params.get("order_id") || activeCheckoutID;
    if (!orderID) return;
    activeCheckoutID = orderID;
    sessionStorage.setItem("stroy.billing.order_id", orderID);
    // The bank says on the return URL whether the payment went through. Without
    // reading it, a cancelled payment was polled forever under "the bank is
    // still processing".
    if (params.get("payment_result") === "failed") {
      showNotice(
        "Платёж не прошёл или был отменён. Можно начать оплату заново.",
        "error",
      );
      await request("/api/v1/subscriptions/checkout/cancel", { method: "POST" }).catch(() => {});
      clearCheckoutState();
      return;
    }
    showNotice("Проверяем статус платежа…");
    await refreshCheckoutStatus(orderID);
  }

  function clearCheckoutState() {
    if (pollingTimer) window.clearTimeout(pollingTimer);
    pollingTimer = 0;
    sessionStorage.removeItem("stroy.billing.order_id");
    activeCheckoutID = "";
    elements.payButton.hidden = false;
    elements.payButton.disabled = false;
  }

  async function refreshCheckoutStatus(orderID) {
    try {
      const result = await request(
        `/api/v1/subscriptions/checkout?order_id=${encodeURIComponent(orderID)}`,
      );
      if (result.status === "paid") {
        showNotice("Платёж подтверждён. Тариф активирован для этого аккаунта — войдите в приложение STROY тем же номером.");
        const subscription = await request("/api/v1/subscriptions/status");
        const endsAt = subscription.ends_at
          ? new Intl.DateTimeFormat("ru-RU", { dateStyle: "long" }).format(new Date(subscription.ends_at))
          : "";
        elements.currentSubscription.textContent = `Текущий тариф: ${planName(subscription.plan)}. Действует до ${endsAt}.`;
        if (pollingTimer) window.clearTimeout(pollingTimer);
        pollingTimer = 0;
        // Leaving an enabled "Оплатить" button right after a confirmed payment
        // invited a second charge for the same month.
        elements.payButton.hidden = true;
        elements.payButton.disabled = true;
        sessionStorage.removeItem("stroy.billing.order_id");
        activeCheckoutID = "";
        return;
      }
      if (result.status === "canceled") {
        showNotice("Счёт отменён или срок его действия закончился. При необходимости создайте новый счёт.", "error");
        clearCheckoutState();
      } else {
        showNotice("Банк ещё обрабатывает платёж. Статус обновляется автоматически.");
        pollingTimer = window.setTimeout(() => refreshCheckoutStatus(orderID), 8000);
      }
    } catch (error) {
      // One failed request must not stop the checks: the payment may well have
      // gone through while the connection was down.
      showNotice(`${error.message} Проверим ещё раз автоматически.`, "error");
      pollingTimer = window.setTimeout(() => refreshCheckoutStatus(orderID), 10000);
    }
  }

  function createIdempotencyKey() {
    if (globalThis.crypto?.randomUUID) return crypto.randomUUID();
    const values = new Uint8Array(24);
    crypto.getRandomValues(values);
    return Array.from(values, (value) => value.toString(16).padStart(2, "0")).join("");
  }

  function isValidBankURL(value) {
    try {
      const url = new URL(value);
      return url.protocol === "https:" && (url.hostname === "dengi.kg" || url.hostname.endsWith(".dengi.kg"));
    } catch (_) {
      return false;
    }
  }

  function isValidBankAppURL(value) {
    try {
      const url = new URL(value);
      return url.protocol === "https:" &&
        url.hostname === "o.kg" &&
        !url.port &&
        !url.username &&
        !url.password &&
        url.pathname === "/l/a" &&
        url.searchParams.get("t") === "wl_unpbill" &&
        Boolean(url.searchParams.get("id")) &&
        !url.hash;
    } catch (_) {
      return false;
    }
  }

  function isMobileBrowser() {
    return navigator.userAgentData?.mobile === true ||
      /Android|iPhone|iPad|iPod/i.test(navigator.userAgent) ||
      (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
  }

  elements.phoneForm.addEventListener("submit", requestCode);
  elements.codeForm.addEventListener("submit", verifyCode);
  elements.changePhone.addEventListener("click", () => {
    stopResendCooldown();
    elements.phone.disabled = false;
    elements.phoneForm.hidden = false;
    elements.codeForm.hidden = true;
    elements.code.value = "";
    showNotice("");
  });
  elements.resendCode?.addEventListener("click", () => sendCode({ resend: true }));
  elements.logout.addEventListener("click", () => {
    if (accessToken && refreshToken) {
      // Revoke the server-side session; logout must not wait on the network.
      request("/api/v1/auth/session/logout", {
        method: "POST",
        body: JSON.stringify({ refresh_token: refreshToken }),
      }).catch(() => {});
    }
    clearSession();
    elements.phone.value = "";
    showNotice("Вы вышли из аккаунта.");
  });
  elements.payButton.addEventListener("click", startCheckout);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible" || !activeCheckoutID) return;
    if (pollingTimer) window.clearTimeout(pollingTimer);
    refreshCheckoutStatus(activeCheckoutID);
  });
  document.querySelectorAll('input[name="period"]').forEach((input) => {
    input.addEventListener("change", (event) => {
      billingPeriod = event.target.value;
      renderPlans();
    });
  });

  if (accessToken) {
    elements.loginPanel.hidden = true;
    loadAccount();
  }
})();

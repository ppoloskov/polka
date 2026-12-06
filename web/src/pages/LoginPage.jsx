import { t } from "../i18n";
import { useState } from "react";
import { buildUrl } from "../api/api";
import { login } from "../api/auth";
import "./LoginPage.css";

const getAuthError = () => {
  const fromSearch = new URLSearchParams(window.location.search).get("authError");
  if (fromSearch) return fromSearch;
  const hash = window.location.hash || "";
  const qIdx = hash.indexOf("?");
  if (qIdx >= 0) {
    return new URLSearchParams(hash.slice(qIdx)).get("authError");
  }
  return null;
};

const LoginPage = ({ onLogin, authProviders }) => {
  const [user, setUser] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState(null);
  const [busy, setBusy] = useState(false);

  const oidcEnabled = Boolean(authProviders?.oidc?.enabled);
  const oidcName = authProviders?.oidc?.name || "OIDC";
  const oidcUrl = buildUrl(authProviders?.oidc?.loginUrl || "/auth/oidc/login");
  const showLocal = authProviders?.localLogin !== false;
  const authError = getAuthError();

  const submit = (e) => {
    e.preventDefault();
    if (!user || !password || busy) return;
    setBusy(true);
    setError(null);
    login({ login: user, password })
      .then((res) => onLogin(res.user))
      .catch((err) => {
        setError(err.status === 401 ? t("login.bad") : t("login.fail"));
      })
      .finally(() => setBusy(false));
  };

  return (
    <div className="login-page">
      <div className="login-card">
        <img className="login-card__logo" src="/icons/logo.png" alt="" aria-hidden="true" />
        <h1 className="login-card__title">{t("brand")}</h1>
        <p className="login-card__subtitle">{t("login.subtitle")}</p>

        {authError && (
          <div className="login-card__banner" role="alert">
            {t("login.authError", { error: authError })}
          </div>
        )}

        {oidcEnabled && (
          <a className="btn btn-primary login-card__oidc" href={oidcUrl}>
            {t("login.oidc", { name: oidcName })}
          </a>
        )}

        {oidcEnabled && showLocal && (
          <div className="login-card__divider">
            <span>{t("login.or")}</span>
          </div>
        )}

        {showLocal && (
          <form className="login-card__form" onSubmit={submit}>
            <label className="login-card__field">
              <span>{t("login.login")}</span>
              <input
                type="text"
                autoComplete="username"
                autoFocus={!oidcEnabled}
                value={user}
                onChange={(e) => setUser(e.target.value)}
              />
            </label>

            <label className="login-card__field">
              <span>{t("login.password")}</span>
              <input
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </label>

            {error && <div className="login-card__error">{error}</div>}

            <button
              type="submit"
              className={`btn ${oidcEnabled ? "btn-ghost" : "btn-primary"} login-card__submit`}
              disabled={busy}
            >
              {busy ? t("login.busy") : t("login.submit")}
            </button>
          </form>
        )}
      </div>
    </div>
  );
};

export default LoginPage;

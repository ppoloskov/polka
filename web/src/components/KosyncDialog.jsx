import { t } from "../i18n";
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import "./KosyncDialog.css";
import { fetchKosync, setKosyncPassword } from "../api/kosync";
import {
  createAppPassword,
  deleteAppPassword,
  fetchAppPasswords,
} from "../api/appPasswords";

const formatDate = (value) => {
  if (!value) return "";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleDateString();
};

// Device sync (KOReader/kosync) & OPDS app passwords setup.
const KosyncDialog = ({ onClose }) => {
  const queryClient = useQueryClient();
  const [password, setPassword] = useState("");
  const [msg, setMsg] = useState(null);

  const [label, setLabel] = useState("");
  const [createdSecret, setCreatedSecret] = useState("");
  const [copied, setCopied] = useState(false);
  const [appPwdMsg, setAppPwdMsg] = useState(null);
  const copyTimerRef = useRef(null);

  const serverUrl = window.location.origin + "/";

  useEffect(() => {
    const onKeyDown = (e) => {
      if (e.key === "Escape") onClose?.();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      clearTimeout(copyTimerRef.current);
    };
  }, [onClose]);

  const kosyncQuery = useQuery({
    queryKey: ["kosync"],
    queryFn: ({ signal }) => fetchKosync({ signal }),
    retry: false,
  });

  const enabled = kosyncQuery.isPending
    ? null
    : kosyncQuery.isError
      ? false
      : Boolean(kosyncQuery.data?.enabled);
  const login = kosyncQuery.data?.login ?? "";

  const kosyncMutation = useMutation({
    mutationFn: (pwd) => setKosyncPassword(pwd),
    onSuccess: (_res, pwd) => {
      const nextEnabled = Boolean(pwd);
      queryClient.setQueryData(["kosync"], (prev) => ({
        ...(prev ?? {}),
        enabled: nextEnabled,
      }));
      if (nextEnabled) setPassword("");
      setMsg({
        ok: true,
        text: nextEnabled ? t("kosync.saved") : t("kosync.disabled"),
      });
    },
    onError: () => setMsg({ ok: false, text: t("kosync.fail") }),
  });

  const save = () => {
    if (password.length < 8) {
      setMsg({ ok: false, text: t("kosync.tooShort") });
      return;
    }
    kosyncMutation.mutate(password);
  };

  const disable = () => {
    kosyncMutation.mutate("");
  };

  const appPasswordsQuery = useQuery({
    queryKey: ["appPasswords"],
    queryFn: ({ signal }) => fetchAppPasswords({ signal }),
    retry: false,
  });

  const createPwdMutation = useMutation({
    mutationFn: (lbl) => createAppPassword(lbl),
    onSuccess: (res) => {
      setLabel("");
      setCreatedSecret(res?.secret ?? "");
      setCopied(false);
      setAppPwdMsg(null);
      queryClient.invalidateQueries({ queryKey: ["appPasswords"] });
    },
    onError: () => setAppPwdMsg({ ok: false, text: t("opdsPwd.fail") }),
  });

  const deletePwdMutation = useMutation({
    mutationFn: (id) => deleteAppPassword(id),
    onSuccess: () => {
      setAppPwdMsg(null);
      queryClient.invalidateQueries({ queryKey: ["appPasswords"] });
    },
    onError: () => setAppPwdMsg({ ok: false, text: t("opdsPwd.fail") }),
  });

  const createPwd = (e) => {
    e?.preventDefault();
    const trimmed = label.trim();
    if (!trimmed || createPwdMutation.isPending) return;
    createPwdMutation.mutate(trimmed);
  };

  const copySecret = async () => {
    if (!createdSecret) return;
    try {
      await navigator.clipboard.writeText(createdSecret);
      setCopied(true);
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopied(false), 1800);
    } catch {
      setAppPwdMsg({ ok: false, text: t("opdsPwd.copyFail") });
    }
  };

  const appPasswords = appPasswordsQuery.data?.passwords ?? [];

  return createPortal(
    <div className="kosync__overlay" onClick={onClose} role="presentation">
      <div
        className="kosync__card"
        onClick={(e) => e.stopPropagation()}
        role="dialog"
        aria-modal="true"
        aria-label={t("kosync.title")}
      >
        <h2>{t("kosync.title")}</h2>
        <p className="kosync__hint">{t("kosync.hint")}</p>
        <ol className="kosync__steps">
          <li>
            {t("kosync.step.server")} <code>{serverUrl}</code>
          </li>
          <li>
            {t("kosync.step.login")} <code>{login}</code>
          </li>
          <li>{t("kosync.step.password")}</li>
        </ol>
        <div className="kosync__row">
          <input
            type="password"
            placeholder={enabled ? t("kosync.newPassword") : t("kosync.password")}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && save()}
          />
          <button
            type="button"
            className="btn btn-primary"
            onClick={save}
            disabled={kosyncMutation.isPending}
          >
            {t("kosync.save")}
          </button>
        </div>
        <div className="kosync__row kosync__row--status">
          <span className={enabled ? "kosync__on" : "kosync__off"}>
            {enabled === null ? t("loading") : enabled ? t("kosync.on") : t("kosync.off")}
          </span>
          {enabled && (
            <button
              type="button"
              className="btn btn-ghost"
              onClick={disable}
              disabled={kosyncMutation.isPending}
            >
              {t("kosync.disable")}
            </button>
          )}
        </div>
        {msg && <div className={msg.ok ? "kosync__ok" : "kosync__error"}>{msg.text}</div>}

        <hr className="kosync__divider" />

        <section className="kosync__section" aria-label={t("opdsPwd.title")}>
          <h3>{t("opdsPwd.title")}</h3>
          <p className="kosync__hint">{t("opdsPwd.hint")}</p>
          <form className="kosync__row" onSubmit={createPwd}>
            <input
              type="text"
              placeholder={t("opdsPwd.labelPh")}
              value={label}
              onChange={(e) => setLabel(e.target.value)}
            />
            <button
              type="submit"
              className="btn btn-primary"
              disabled={!label.trim() || createPwdMutation.isPending}
            >
              {createPwdMutation.isPending ? t("opdsPwd.creating") : t("opdsPwd.create")}
            </button>
          </form>

          {createdSecret && (
            <div className="kosync__secret" role="status">
              <p className="kosync__secret-warn">{t("opdsPwd.saveWarning")}</p>
              <div className="kosync__secret-row">
                <code>{createdSecret}</code>
                <button type="button" className="btn btn-ghost" onClick={copySecret}>
                  {copied ? t("opdsPwd.copied") : t("opdsPwd.copy")}
                </button>
              </div>
            </div>
          )}

          {appPwdMsg && (
            <div className={appPwdMsg.ok ? "kosync__ok" : "kosync__error"}>
              {appPwdMsg.text}
            </div>
          )}

          {appPasswordsQuery.isPending && (
            <div className="kosync__hint">{t("loading")}</div>
          )}

          {!appPasswordsQuery.isPending && appPasswords.length === 0 && (
            <p className="kosync__hint">{t("opdsPwd.empty")}</p>
          )}

          {appPasswords.length > 0 && (
            <ul className="kosync__pwd-list">
              {appPasswords.map((p) => (
                <li key={p.id} className="kosync__pwd-item">
                  <div className="kosync__pwd-meta">
                    <strong>{p.label}</strong>
                    <span>
                      {t("opdsPwd.created", { date: formatDate(p.createdAt) })}
                      {" · "}
                      {p.lastUsedAt
                        ? t("opdsPwd.lastUsed", { date: formatDate(p.lastUsedAt) })
                        : t("opdsPwd.neverUsed")}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="btn btn-ghost"
                    disabled={deletePwdMutation.isPending}
                    onClick={() => deletePwdMutation.mutate(p.id)}
                  >
                    {t("opdsPwd.revoke")}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </section>

        <div className="kosync__row kosync__row--close">
          <button type="button" className="btn btn-ghost" onClick={onClose}>
            {t("kosync.close")}
          </button>
        </div>
      </div>
    </div>,
    document.body
  );
};

export default KosyncDialog;

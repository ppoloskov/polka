import { t } from "../i18n";
import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import BookCard from "../components/BookCard";
import { disconnectSync, fetchOfflineBooks, fetchSyncConfig, fetchSyncInfo, removeOffline, saveSyncConfig, syncNow } from "../api/sync";
import "./SyncPage.css";

const SyncPage = () => {
  const qc = useQueryClient();
  const [restartNeeded, setRestartNeeded] = useState(false);
  const [form, setForm] = useState({ server: "", login: "", password: "" });
  const [formError, setFormError] = useState(null);

  const infoQuery = useQuery({ queryKey: ["syncInfo"], queryFn: ({ signal }) => fetchSyncInfo({ signal }), retry: false });
  const cfgQuery = useQuery({ queryKey: ["syncConfig"], queryFn: ({ signal }) => fetchSyncConfig({ signal }), retry: false });
  const offlineQuery = useQuery({ queryKey: ["offlineBooks"], queryFn: ({ signal }) => fetchOfflineBooks({ signal }), retry: false });

  useEffect(() => {
    if (cfgQuery.data) {
      setForm((prev) => ({ ...prev, server: cfgQuery.data.server ?? prev.server, login: cfgQuery.data.login ?? prev.login }));
    }
  }, [cfgQuery.data]);

  const info = infoQuery.data ?? null;
  const books = offlineQuery.data?.books ?? [];
  const enabled = Boolean(info?.enabled);

  const saveMut = useMutation({
    mutationFn: (payload) => saveSyncConfig(payload),
    onSuccess: () => { setRestartNeeded(true); setFormError(null); setForm((p) => ({ ...p, password: "" })); },
    onError: (err) => setFormError(err.message || t("sync.form.fail")),
  });
  const disconnectMut = useMutation({
    mutationFn: () => disconnectSync(),
    onSuccess: () => setRestartNeeded(true),
    onError: () => alert(t("sync.disconnectFail")),
  });
  const syncMut = useMutation({
    mutationFn: () => syncNow(),
    onSuccess: (res) => qc.setQueryData(["syncInfo"], res),
    onError: () => alert(t("sync.nowFail")),
  });
  const removeMut = useMutation({
    mutationFn: (id) => removeOffline(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["offlineBooks"] }),
  });

  const lastSync = info?.lastSync ? new Date(info.lastSync).toLocaleString() : t("sync.never");

  return (
    <div className="container my-6">
      <h1 className="text-2xl font-bold mb-2">{t("sync.title")}</h1>
      {!enabled && <p className="text-sm text-[var(--fg-muted)] mb-4">{t("sync.intro")}</p>}
      {restartNeeded && <div className="kosync__secret-box my-4"><span dangerouslySetInnerHTML={{ __html: t("sync.restart") }} /></div>}

      {enabled && info && (
        <div className="sync-card flex flex-col gap-2 text-sm">
          <div><span className="text-[var(--fg-muted)] mr-2">{t("sync.addr")}</span>{info.server}</div>
          <div><span className="text-[var(--fg-muted)] mr-2">{t("sync.state")}</span><span className={info.online ? "kosync__ok" : "kosync__error"}>{info.online ? t("sync.online") : t("sync.offline")}</span></div>
          <div><span className="text-[var(--fg-muted)] mr-2">{t("sync.last")}</span>{lastSync}</div>
          <div className="flex gap-4 mt-2">
            <button type="button" className="btn btn-primary" onClick={() => syncMut.mutate()} disabled={syncMut.isPending}>{syncMut.isPending ? t("sync.nowBusy") : t("sync.now")}</button>
            <button type="button" className="btn btn-link text-[var(--danger)]" onClick={() => confirm(t("sync.disconnectConfirm")) && disconnectMut.mutate()}>{t("sync.disconnect")}</button>
          </div>
          <p className="text-xs text-[var(--fg-muted)] mt-1">{t("sync.auto")}</p>
        </div>
      )}

      <form className="sync-card flex flex-col gap-3 max-w-md" onSubmit={(e) => { e.preventDefault(); if (!saveMut.isPending) saveMut.mutate(form); }}>
        <h2 className="text-lg font-semibold m-0">{enabled ? t("sync.form.change") : t("sync.form.new")}</h2>
        <label className="login-card__field"><span>{t("sync.form.server")}</span><input type="url" placeholder="http://192.168.1.10:12791" value={form.server} onChange={(e) => setForm({ ...form, server: e.target.value })} required /></label>
        <label className="login-card__field"><span>{t("login.login")}</span><input type="text" autoComplete="username" value={form.login} onChange={(e) => setForm({ ...form, login: e.target.value })} required /></label>
        <label className="login-card__field"><span>{t("login.password")}</span><input type="password" autoComplete="current-password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} required /></label>
        {formError && <div className="login-card__error">{formError}</div>}
        <button type="submit" className="btn btn-primary self-start" disabled={saveMut.isPending}>{saveMut.isPending ? t("sync.form.checking") : t("sync.form.check")}</button>
      </form>

      {enabled && (
        <section className="my-6">
          <h2 className="text-lg font-semibold mb-3">{t("sync.offlineBooks")}</h2>
          {books.length === 0 ? (
            <p className="text-sm text-[var(--fg-muted)]">{t("sync.offlineEmpty")}</p>
          ) : (
            <div className="booklist-page__grid">
              {books.map((b) => (
                <div className="flex flex-col gap-1" key={b.BookID}>
                  <BookCard book={b} />
                  <button type="button" className="btn btn-link text-xs self-start" onClick={() => removeMut.mutate(b.BookID)}>{t("sync.removeDevice")}</button>
                </div>
              ))}
            </div>
          )}
        </section>
      )}
    </div>
  );
};

export default SyncPage;

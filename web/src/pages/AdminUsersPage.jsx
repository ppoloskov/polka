import { t } from "../i18n";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createUser, deleteUser, fetchUsers, updateUser } from "../api/auth";
import "./AdminUsersPage.css";

const emptyForm = { login: "", password: "", displayName: "", role: "user" };

const AdminUsersPage = ({ me }) => {
  const qc = useQueryClient();
  const [form, setForm] = useState(emptyForm);
  const usersQuery = useQuery({ queryKey: ["adminUsers"], queryFn: ({ signal }) => fetchUsers({ signal }) });
  const users = usersQuery.data?.users ?? [];

  const showError = (err) => {
    if (err.status === 409) {
      alert(String(err.message).includes("admin") ? t("users.lastAdmin") : t("users.loginTaken"));
    } else {
      alert(t("users.opFail"));
    }
  };
  const invalidate = () => qc.invalidateQueries({ queryKey: ["adminUsers"] });

  const createMut = useMutation({
    mutationFn: (payload) => createUser(payload),
    onSuccess: () => { setForm(emptyForm); invalidate(); },
    onError: showError,
  });
  const updateMut = useMutation({
    mutationFn: ({ id, patch }) => updateUser(id, patch),
    onSuccess: (_, { alertDone }) => { if (alertDone) alert(t("users.passwordDone")); invalidate(); },
    onError: showError,
  });
  const deleteMut = useMutation({
    mutationFn: (id) => deleteUser(id),
    onSuccess: invalidate,
    onError: showError,
  });

  const submit = (e) => {
    e.preventDefault();
    if (!form.login || !form.password || createMut.isPending) return;
    createMut.mutate(form);
  };

  const resetPassword = (u) => {
    const password = prompt(t("users.passwordPrompt", { login: u.login }));
    if (password) updateMut.mutate({ id: u.id, patch: { password }, alertDone: true });
  };

  return (
    <div className="container users-page">
      <header className="users-page__header my-6">
        <h1 className="text-2xl font-bold">{t("users.title")}</h1>
        <p className="text-sm text-[var(--fg-muted)]">{t("users.hint")}</p>
      </header>

      {usersQuery.isLoading && <div>{t("loading")}</div>}
      {usersQuery.isError && <div className="homepage__error">{t("users.loadFail")}</div>}

      {!usersQuery.isLoading && !usersQuery.isError && (
        <div className="admin-section overflow-x-auto">
          <table className="admin-users__table">
            <thead>
              <tr>
                <th>{t("users.login")}</th>
                <th>{t("users.name")}</th>
                <th>{t("users.role")}</th>
                <th>{t("users.status")}</th>
                <th aria-label="actions" />
              </tr>
            </thead>
            <tbody>
              {users.map((u) => (
                <tr key={u.id} className={u.disabled ? "opacity-50" : ""}>
                  <td>{u.login}{u.id === me?.id && <span className="tag ml-2">{t("users.you")}</span>}</td>
                  <td>{u.displayName || "—"}</td>
                  <td><span className="tag">{u.role === "admin" ? t("users.admin") : t("users.reader")}</span></td>
                  <td>{u.disabled ? t("users.disabled") : t("users.active")}</td>
                  <td className="flex gap-3 flex-wrap">
                    <button type="button" className="btn btn-link" onClick={() => resetPassword(u)}>{t("users.password")}</button>
                    <button type="button" className="btn btn-link" onClick={() => updateMut.mutate({ id: u.id, patch: { role: u.role === "admin" ? "user" : "admin" } })}>
                      {u.role === "admin" ? t("users.makeReader") : t("users.makeAdmin")}
                    </button>
                    <button type="button" className="btn btn-link" onClick={() => updateMut.mutate({ id: u.id, patch: { disabled: !u.disabled } })}>
                      {u.disabled ? t("users.enable") : t("users.disable")}
                    </button>
                    <button type="button" className="btn btn-link text-[var(--danger)]" onClick={() => confirm(t("users.deleteConfirm", { login: u.login })) && deleteMut.mutate(u.id)}>
                      {t("users.delete")}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <form className="admin-section" onSubmit={submit}>
        <h2 className="text-lg font-semibold mb-3">{t("users.new")}</h2>
        <div className="kosync__row">
          <input type="text" placeholder={t("users.login")} autoComplete="off" value={form.login} onChange={(e) => setForm({ ...form, login: e.target.value })} />
          <input type="password" placeholder={t("users.password")} autoComplete="new-password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
          <input type="text" placeholder={t("users.namePh")} value={form.displayName} onChange={(e) => setForm({ ...form, displayName: e.target.value })} />
          <select className="px-3 py-2 rounded-lg border border-[var(--border)] bg-[var(--bg)] text-sm" value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })}>
            <option value="user">{t("users.reader")}</option>
            <option value="admin">{t("users.admin")}</option>
          </select>
          <button type="submit" className="btn btn-primary" disabled={createMut.isPending || !form.login || !form.password}>{t("users.create")}</button>
        </div>
      </form>
    </div>
  );
};

export default AdminUsersPage;

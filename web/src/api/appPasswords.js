import { deleteJson, getJson, postJson } from "./api";

export const fetchAppPasswords = ({ signal } = {}) =>
  getJson("api/v1/me/app-passwords", { signal });

export const createAppPassword = (label) =>
  postJson("api/v1/me/app-passwords", { label });

export const deleteAppPassword = (id) =>
  deleteJson(`api/v1/me/app-passwords/${encodeURIComponent(id)}`);

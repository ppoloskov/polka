import { getJson, postJson } from "./api";

export const fetchMe = ({ signal } = {}) => getJson("auth/me", { signal });

export const login = ({ login: user, password }, { signal } = {}) =>
  postJson("auth/login", { login: user, password }, { signal });

export const logout = () => postJson("auth/logout", {});

export const fetchUsers = ({ signal } = {}) => getJson("admin/users", { signal });

export const createUser = (payload) => postJson("admin/users", payload);

export const updateUser = (id, payload) => postJson(`admin/users/${id}`, payload);

export const deleteUser = (id) => postJson(`admin/users/${id}/delete`, {});

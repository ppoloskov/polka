import { getJson, postJson } from "./api";

export const fetchKosync = ({ signal } = {}) => getJson("api/v1/me/kosync", { signal });

export const setKosyncPassword = (password) => postJson("api/v1/me/kosync", { password });

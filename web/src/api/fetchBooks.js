import { getJson } from "./api";

const buildQuery = (params) => {
  const usp = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    usp.set(key, String(value));
  }
  const qs = usp.toString();
  return qs ? `?${qs}` : "";
};

const get = (endpoint, params = {}, opts = {}) => {
  const { signal, ...rest } = params ?? {};
  return getJson(`main/getBooks/${endpoint}${buildQuery(rest)}`, {
    signal: opts?.signal ?? signal,
  });
};

export const fetchConfig = (opts = {}) => get("getConfig", {}, opts);

export const fetchHomeShelves = ({ limit, signal } = {}, opts = {}) =>
  get("getHomeShelves", { limit, signal }, opts);

export const fetchCatalogShelves = ({ limit, count, signal } = {}, opts = {}) =>
  get("getCatalogShelves", { limit, count, signal }, opts);

export const fetchShelfBooks = ({ shelfId, limit, offset, signal } = {}, opts = {}) =>
  get("getShelfBooks", { shelfId, limit, offset, signal }, opts);

export const fetchSearchStats = ({ search, selectedGroupID, signal } = {}, opts = {}) =>
  get("getSearchStats", { search, selectedGroupID, signal }, opts);

export const fetchSearchTitles = ({ search, selectedGroupID, signal } = {}, opts = {}) =>
  get("getSearchTitles", { search, selectedGroupID, signal }, opts);

export const fetchSearchAuthors = ({ search, selectedGroupID, signal } = {}, opts = {}) =>
  get("getSearchAuthors", { search, selectedGroupID, signal }, opts);

export const fetchSearchSeries = ({ search, selectedGroupID, signal } = {}, opts = {}) =>
  get("getSearchSeries", { search, selectedGroupID, signal }, opts);

export const fetchSearchGenres = ({ search, signal } = {}, opts = {}) =>
  get("getSearchGenres", { search, signal }, opts);

export const fetchAuthorBooks = ({ selectedItemID, selectedGroupID, signal } = {}, opts = {}) =>
  get("getSearchAuthorBooks", { selectedItemID, selectedGroupID, signal }, opts);

export const fetchSeriesBooks = ({ selectedItemID, selectedGroupID, signal } = {}, opts = {}) =>
  get("getSearchSeriesBooks", { selectedItemID, selectedGroupID, signal }, opts);

export const fetchBookForm = ({ selectedItemID, signal } = {}, opts = {}) =>
  get("getBookForm", { selectedItemID, signal }, opts);

export const fetchExternalEnrichment = ({ bookId, title, author, isbn, signal } = {}, opts = {}) =>
  get("getExternalEnrichment", { bookId, title, author, isbn, signal }, opts);

export const fetchSimilarBooks = ({ bookId, title, author, signal } = {}, opts = {}) =>
  get("getSimilarBooks", { bookId, title, author, signal }, opts);

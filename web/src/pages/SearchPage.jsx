import { t } from "../i18n";
import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import BookCard from "../components/BookCard";
import Shelf from "../components/Shelf";
import {
  fetchCatalogShelves,
  fetchSearchAuthors,
  fetchSearchGenres,
  fetchSearchSeries,
  fetchSearchStats,
  fetchSearchTitles,
} from "../api/fetchBooks";
import { safeStorage } from "../utils/safeStorage";
import "./SearchPage.css";

const SCOPES = () => [
  { id: "bookTitles", label: t("scope.titles"), statKey: "bookTitles" },
  { id: "authors", label: t("scope.authors"), statKey: "authors" },
  { id: "bookSeries", label: t("scope.series"), statKey: "bookSeries" },
  { id: "genres", label: t("scope.genres"), statKey: "genres" },
];

const LOADER_BY_SCOPE = {
  bookTitles: fetchSearchTitles,
  authors: fetchSearchAuthors,
  bookSeries: fetchSearchSeries,
  genres: fetchSearchGenres,
};

const SearchPage = ({ config }) => {
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();

  const query = searchParams.get("q") ?? "";
  const rawScope = searchParams.get("scope") ?? "bookTitles";
  const scope = Object.hasOwn(LOADER_BY_SCOPE, rawScope) ? rawScope : "bookTitles";
  const groupId = searchParams.get("group") ?? null;

  const [listView, setListView] = useState(
    () => safeStorage.getItem("polka-book-list-view") === "list"
  );
  const setView = (list) => {
    setListView(list);
    safeStorage.setItem("polka-book-list-view", list ? "list" : "grid");
  };

  const enabled = query.trim().length >= 3 || Boolean(groupId);

  const statsQuery = useQuery({
    queryKey: ["searchStats", query, groupId],
    queryFn: ({ signal }) =>
      fetchSearchStats({ search: query, selectedGroupID: groupId, signal }),
    enabled,
  });

  const resultsQuery = useQuery({
    queryKey: ["searchResults", scope, query, groupId],
    queryFn: ({ signal }) =>
      LOADER_BY_SCOPE[scope]({ search: query, selectedGroupID: groupId, signal }),
    enabled,
  });

  const catalogQuery = useQuery({
    queryKey: ["catalogShelves"],
    queryFn: ({ signal }) => fetchCatalogShelves({ signal }),
    enabled: !enabled,
  });

  const stats = enabled ? (statsQuery.data?.searchStats ?? null) : null;
  const res = resultsQuery.data;
  const results = enabled
    ? (res?.titlesList ?? res?.authorsList ?? res?.seriesList ?? res?.genresList ?? [])
    : [];
  const loading = enabled && resultsQuery.isPending;
  const searchError = enabled && resultsQuery.isError;

  const catalogShelves = !enabled ? (catalogQuery.data?.shelves ?? []) : [];
  const catalogLoading = !enabled && catalogQuery.isPending;

  const setScope = (next) => {
    const params = new URLSearchParams(searchParams);
    params.set("scope", next);
    setSearchParams(params, { replace: true });
  };

  const setGroup = (next) => {
    const params = new URLSearchParams(searchParams);
    if (next) {
      params.set("group", String(next));
    } else {
      params.delete("group");
    }
    setSearchParams(params, { replace: true });
  };

  const headline = useMemo(() => {
    if (groupId && config?.groups) {
      const grp = config.groups.find(
        (g) => String(g.GroupID) === String(groupId)
      );
      if (grp) return t("search.group", { name: grp.Title });
    }
    if (query) return t("search.headline", { q: query });
    return t("search.catalog");
  }, [config, groupId, query]);

  return (
    <div className="container search-page">
      <header className="search-page__header">
        <h1>{headline}</h1>
        {!enabled && <p className="search-page__hint">{t("search.hint")}</p>}
      </header>

      {config?.groups?.length ? (
        <div className="search-page__groups">
          <button
            type="button"
            className={`search-page__group ${!groupId ? "is-active" : ""}`}
            onClick={() => setGroup(null)}
          >
            {t("search.all")}
          </button>
          {config.groups.map((g) => (
            <button
              type="button"
              key={g.GroupID}
              className={`search-page__group ${
                String(groupId) === String(g.GroupID) ? "is-active" : ""
              }`}
              onClick={() => setGroup(g.GroupID)}
            >
              {g.Title}
              <span className="search-page__group-count">
                {g.numberOfBooks}
              </span>
            </button>
          ))}
        </div>
      ) : null}

      {!enabled && (
        <div className="search-page__catalog">
          {catalogLoading && (
            <div className="search-page__loader">
              {t("search.loadingShelves")}
            </div>
          )}
          {!catalogLoading && catalogShelves.length === 0 && (
            <div className="search-page__empty">{t("search.noShelves")}</div>
          )}
          {catalogShelves.map((shelf) => (
            <Shelf
              key={shelf.id}
              title={shelf.title}
              books={shelf.books}
              subtitle={shelf.subtitle}
              onSeeAll={
                shelf.hasMore
                  ? () =>
                      navigate(`/shelf/${encodeURIComponent(shelf.id)}`, {
                        state: { title: shelf.title },
                      })
                  : undefined
              }
            />
          ))}
        </div>
      )}

      {enabled && (
        <div className="search-page__scope-tabs">
          {SCOPES().map((s) => (
            <button
              type="button"
              key={s.id}
              className={`search-page__scope ${scope === s.id ? "is-active" : ""}`}
              onClick={() => setScope(s.id)}
            >
              {s.label}
              {stats && (
                <span className="search-page__scope-count">
                  {stats[s.statKey] ?? 0}
                </span>
              )}
            </button>
          ))}
        </div>
      )}

      {enabled && loading && (
        <div className="search-page__loader">{t("loading")}</div>
      )}

      {enabled && !loading && searchError && (
        <div className="search-page__empty">{t("search.loadError")}</div>
      )}

      {enabled && !loading && !searchError && scope === "bookTitles" && (
        <>
          <div
            className="booklist-page__views"
            role="group"
            aria-label={t("booklist.view")}
          >
            <button
              type="button"
              className={`btn ${!listView ? "btn-primary" : "btn-ghost"}`}
              onClick={() => setView(false)}
            >
              {t("booklist.grid")}
            </button>
            <button
              type="button"
              className={`btn ${listView ? "btn-primary" : "btn-ghost"}`}
              onClick={() => setView(true)}
            >
              {t("booklist.list")}
            </button>
          </div>
          <div
            className={`search-page__grid ${listView ? "search-page__grid--list" : ""}`}
          >
            {results.map((book) => (
              <BookCard key={book.BookID} book={book} size={listView ? "sm" : "md"} />
            ))}
            {results.length === 0 && (
              <div className="search-page__empty">{t("search.noBooks")}</div>
            )}
          </div>
        </>
      )}

      {enabled && !loading && !searchError && scope === "authors" && (
        <ul className="search-page__list">
          {results.map((a) => (
            <li key={a.AuthorID}>
              <Link
                to={`/author/${a.AuthorID}`}
                state={{ title: a.Authors }}
                className="search-page__list-link"
              >
                <span>{a.Authors}</span>
                <span className="tag">{t("books.count", { n: a.Books })}</span>
              </Link>
            </li>
          ))}
          {results.length === 0 && (
            <div className="search-page__empty">{t("search.noAuthors")}</div>
          )}
        </ul>
      )}

      {enabled && !loading && !searchError && scope === "genres" && (
        <ul className="search-page__list">
          {results.map((g) => (
            <li key={g.GenreCode}>
              <Link
                to={`/shelf/${encodeURIComponent(`genre_${g.GenreCode}`)}`}
                state={{ title: g.GenreName }}
                className="search-page__list-link"
              >
                <span>{g.GenreName}</span>
                <span className="tag">{t("books.count", { n: g.Books })}</span>
              </Link>
            </li>
          ))}
          {results.length === 0 && (
            <div className="search-page__empty">{t("search.noGenres")}</div>
          )}
        </ul>
      )}

      {enabled && !loading && !searchError && scope === "bookSeries" && (
        <ul className="search-page__list">
          {results.map((s) => (
            <li key={s.SeriesID}>
              <Link
                to={`/series/${s.SeriesID}`}
                state={{ title: s.SeriesTitle }}
                className="search-page__list-link"
              >
                <span>{s.SeriesTitle}</span>
                <span className="tag">{t("books.count", { n: s.Books })}</span>
              </Link>
            </li>
          ))}
          {results.length === 0 && (
            <div className="search-page__empty">{t("search.noSeries")}</div>
          )}
        </ul>
      )}
    </div>
  );
};

export default SearchPage;

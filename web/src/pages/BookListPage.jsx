import { t } from "../i18n";
import { useEffect, useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useLocation, useNavigate, useParams } from "react-router-dom";
import BookCard from "../components/BookCard";
import { fetchAuthorBooks, fetchSeriesBooks, fetchShelfBooks } from "../api/fetchBooks";
import { exportUrl } from "../api/manage";
import { safeStorage } from "../utils/safeStorage";
import "./BookListPage.css";

const FETCHERS = {
  author: fetchAuthorBooks,
  series: fetchSeriesBooks,
  shelf: fetchShelfBooks,
};

const KIND_LABEL = () => ({
  author: t("scope.authors"),
  series: t("scope.series"),
  shelf: t("nav.catalog"),
});

const BookListPage = ({ kind }) => {
  const params = useParams();
  const id =
    kind === "author" ? params.authorId : kind === "series" ? params.seriesId : params.shelfId;
  const location = useLocation();
  const navigate = useNavigate();

  const passedTitle = location.state?.title;
  const fetcher = FETCHERS[kind];
  const label = KIND_LABEL()[kind];

  const [listView, setListView] = useState(
    () => safeStorage.getItem("polka-book-list-view") === "list"
  );
  const [groupSeries, setGroupSeries] = useState(true);
  const [language, setLanguage] = useState("");

  useEffect(() => {
    setLanguage("");
  }, [kind, id]);

  const setView = (list) => {
    setListView(list);
    safeStorage.setItem("polka-book-list-view", list ? "list" : "grid");
  };

  const shelfQuery = useInfiniteQuery({
    queryKey: ["bookList", "shelf", id],
    queryFn: ({ pageParam = 0, signal }) =>
      fetchShelfBooks({ shelfId: id, offset: pageParam, signal }),
    initialPageParam: 0,
    getNextPageParam: (lastPage) =>
      lastPage?.hasMore ? Number(lastPage.nextOffset ?? 0) : undefined,
    enabled: Boolean(id) && kind === "shelf",
  });

  const itemQuery = useQuery({
    queryKey: ["bookList", kind, id],
    queryFn: ({ signal }) => fetcher({ selectedItemID: id, signal }),
    enabled: Boolean(id) && kind !== "shelf" && Boolean(fetcher),
  });

  const books =
    kind === "shelf"
      ? (shelfQuery.data?.pages.flatMap((p) => p?.titlesList ?? []) ?? [])
      : (itemQuery.data?.titlesList ?? []);
  const resolvedTitle =
    kind === "shelf"
      ? (shelfQuery.data?.pages?.[0]?.title ?? "")
      : (itemQuery.data?.title ?? "");
  const loading = kind === "shelf" ? shelfQuery.isPending : itemQuery.isPending;
  const error = kind === "shelf" ? shelfQuery.error : itemQuery.error;
  const hasMore = kind === "shelf" ? Boolean(shelfQuery.hasNextPage) : false;
  const loadingMore = kind === "shelf" ? shelfQuery.isFetchingNextPage : false;

  const sortedBooks =
    kind === "series"
      ? [...books].sort((a, b) => {
          const ax = parseInt(a.SeqNumber, 10);
          const bx = parseInt(b.SeqNumber, 10);
          if (Number.isNaN(ax) && Number.isNaN(bx)) return 0;
          if (Number.isNaN(ax)) return 1;
          if (Number.isNaN(bx)) return -1;
          return ax - bx;
        })
      : books;

  const languages = [...new Set(books.map((book) => book.Lang).filter(Boolean))].sort();
  const visibleBooks =
    kind === "author" && language
      ? sortedBooks.filter((book) => book.Lang === language)
      : sortedBooks;

  const groupedBooks =
    kind === "author" && groupSeries
      ? visibleBooks.reduce((groups, book) => {
          const key = book.SeriesTitle || t("booklist.noSeries");
          let list = groups.get(key);
          if (!list) {
            list = [];
            groups.set(key, list);
          }
          list.push(book);
          return groups;
        }, new Map())
      : null;

  const loadMore = () => {
    if (kind !== "shelf" || loadingMore || !hasMore) return;
    shelfQuery.fetchNextPage();
  };

  return (
    <div className="container booklist-page">
      <button type="button" className="btn btn-link booklist-page__back" onClick={() => navigate(-1)}>
        {t("back")}
      </button>

      <header className="booklist-page__header">
        <p className="booklist-page__eyebrow">{label}</p>
        <h1 className="booklist-page__title">{passedTitle || resolvedTitle || label}</h1>
        {!loading && books.length > 0 && (
          <p className="booklist-page__count">
            {t("books.count", { n: visibleBooks.length })}
            {visibleBooks.length > 0 && visibleBooks.length <= 500 && (
              <>
                {" · "}
                <a className="root-footer__link" href={exportUrl(visibleBooks.map((b) => b.BookID))}>
                  {t("downloadAll")}
                </a>
              </>
            )}
          </p>
        )}
      </header>

      {!loading && !error && books.length > 0 && (
        <div className="booklist-page__controls">
          <div className="booklist-page__views" role="group" aria-label={t("booklist.view")}>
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
          {kind === "author" && (
            <>
              <label>
                {t("booklist.language")}{" "}
                <select value={language} onChange={(event) => setLanguage(event.target.value)}>
                  <option value="">{t("booklist.allLanguages")}</option>
                  {languages.map((lang) => (
                    <option key={lang} value={lang}>
                      {lang}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={groupSeries}
                  onChange={(event) => setGroupSeries(event.target.checked)}
                />{" "}
                {t("booklist.groupSeries")}
              </label>
            </>
          )}
        </div>
      )}

      {loading && <div className="booklist-page__loader">{t("loading")}</div>}

      {error && !loading && (
        <div className="booklist-page__error">{t("lists.loadFail")}</div>
      )}

      {!loading && !error && visibleBooks.length === 0 && (
        <div className="booklist-page__error">
          {t("search.noBooks")}{" "}
          <Link to="/" className="root-footer__link">
            {t("book.toHome")}
          </Link>
        </div>
      )}

      {!loading && !error && visibleBooks.length > 0 && (
        <>
          {groupedBooks ? (
            Array.from(groupedBooks.entries()).map(([group, items]) => (
              <section className="booklist-page__group" key={group}>
                <h2>{group}</h2>
                <div className={`booklist-page__grid ${listView ? "booklist-page__grid--list" : ""}`}>
                  {items.map((book) => (
                    <BookCard key={book.BookID} book={book} size={listView ? "sm" : "md"} />
                  ))}
                </div>
              </section>
            ))
          ) : (
            <div className={`booklist-page__grid ${listView ? "booklist-page__grid--list" : ""}`}>
              {visibleBooks.map((book) => (
                <BookCard key={book.BookID} book={book} size={listView ? "sm" : "md"} />
              ))}
            </div>
          )}
          {kind === "shelf" && hasMore && (
            <div style={{ display: "flex", justifyContent: "center", marginTop: 20 }}>
              <button
                type="button"
                className="btn btn-primary"
                onClick={loadMore}
                disabled={loadingMore}
              >
                {loadingMore ? t("loading") : t("lists.more")}
              </button>
            </div>
          )}
        </>
      )}
    </div>
  );
};

export default BookListPage;

import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import api from "../api/api";
import RatingStars from "./RatingStars";
import "./BookCard.css";

const renderAuthors = (book) => {
  if (Array.isArray(book.Authors) && book.Authors.length > 0) {
    return book.Authors.map((author, index) => {
      const id = author.ID ?? author.id;
      const name = author.Name ?? author.name ?? "";
      return (
        <span key={`${id ?? name}-${index}`}>
          {index > 0 && ", "}
          {id ? <Link to={`/author/${id}`}>{name}</Link> : name}
        </span>
      );
    });
  }

  const { AuthorsNames, AuthorIDs } = book;
  if (!AuthorsNames) return null;

  if (Array.isArray(AuthorIDs) && AuthorIDs.length === 1 && AuthorIDs[0]) {
    return <Link to={`/author/${AuthorIDs[0]}`}>{AuthorsNames}</Link>;
  }

  const parts = AuthorsNames.split(", ");
  if (Array.isArray(AuthorIDs) && parts.length === AuthorIDs.length) {
    return parts.map((name, index) =>
      AuthorIDs[index] ? (
        <span key={`${AuthorIDs[index]}-${index}`}>
          {index > 0 && ", "}
          <Link to={`/author/${AuthorIDs[index]}`}>{name}</Link>
        </span>
      ) : (
        <span key={`${name}-${index}`}>
          {index > 0 && ", "}
          {name}
        </span>
      )
    );
  }

  return AuthorsNames;
};

const BookCard = ({ book, size = "md" }) => {
  const [coverFailed, setCoverFailed] = useState(false);

  useEffect(() => {
    setCoverFailed(false);
  }, [book?.BookID]);

  if (!book) return null;

  const { BookID, Title, AuthorsNames, SeriesTitle, SeqNumber, Year, LibRate, ReadingProgress } = book;

  const initials = (Title || "").trim().slice(0, 2).toUpperCase();
  const seriesLabel =
    SeriesTitle && SeqNumber
      ? `${SeriesTitle} · ${SeqNumber}`
      : SeriesTitle || (Year ? `${Year}` : "");

  const authorsContent = renderAuthors(book);
  const authorsTitle =
    AuthorsNames ||
    (Array.isArray(book.Authors) ? book.Authors.map((a) => a.Name ?? a.name).filter(Boolean).join(", ") : "");

  return (
    <article className={`book-card book-card--${size}`}>
      <Link to={`/book/${BookID}`} className="book-card__cover-link" aria-label={Title}>
        <div className="book-card__cover">
          {coverFailed ? (
            <div className="book-card__cover-fallback">
              <span>{initials || "?"}</span>
            </div>
          ) : (
            <img
              src={api.coverUrl(BookID, `${Title}:${AuthorsNames ?? authorsTitle}`)}
              alt=""
              loading="lazy"
              onError={() => setCoverFailed(true)}
            />
          )}
          {LibRate > 0 && (
            <div className="book-card__rating-badge">
              <RatingStars value={LibRate} size="sm" showNumeric={false} />
            </div>
          )}
          {typeof ReadingProgress === "number" && (
            <div className="book-card__progress" title={`${Math.round(ReadingProgress * 100)}%`}>
              <div
                className="book-card__progress-fill"
                style={{ width: `${Math.max(2, Math.round(ReadingProgress * 100))}%` }}
              />
            </div>
          )}
        </div>
      </Link>

      <div className="book-card__meta">
        <Link to={`/book/${BookID}`} className="book-card__title" title={Title}>
          {Title}
        </Link>
        {authorsContent && (
          <div className="book-card__author" title={authorsTitle}>
            {authorsContent}
          </div>
        )}
        {seriesLabel && <div className="book-card__series">{seriesLabel}</div>}
      </div>
    </article>
  );
};

export default BookCard;

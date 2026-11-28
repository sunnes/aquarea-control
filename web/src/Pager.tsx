/** Prev / "Page x of y" / Next under a paged list; hidden when there is one page. */
export default function Pager({
  page,
  pages,
  onPage,
  label,
}: {
  page: number
  pages: number
  onPage: (p: number) => void
  label: string
}) {
  if (pages <= 1) return null
  return (
    <nav className="pager" aria-label={`${label} pages`}>
      <button type="button" className="btn btn-quiet" onClick={() => onPage(page - 1)} disabled={page <= 1}>
        ‹ Prev
      </button>
      <span className="pager-pos muted small" aria-live="polite">
        Page {page} of {pages}
      </span>
      <button type="button" className="btn btn-quiet" onClick={() => onPage(page + 1)} disabled={page >= pages}>
        Next ›
      </button>
    </nav>
  )
}

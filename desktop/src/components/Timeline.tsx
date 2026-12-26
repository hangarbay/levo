import type { TimelineEntry } from "../store";

export interface TimelineProps {
  entries: TimelineEntry[];
}

function formatClock(at: number): string {
  if (!at || at <= 0) return "";
  try {
    return new Date(at * 1000).toLocaleTimeString([], {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
  } catch {
    return "";
  }
}

export function Timeline({ entries }: TimelineProps) {
  return (
    <div className="timeline-wrap">
      <h2 className="panel-title">Timeline</h2>
      {entries.length === 0 ? (
        <p className="muted" data-testid="timeline-empty">
          No events yet. Activity from the run appears here in order.
        </p>
      ) : (
        <ol className="timeline" aria-live="polite" aria-label="Run timeline" data-testid="timeline">
          {entries.map((entry) => (
            <li
              key={entry.id}
              className={`timeline-item timeline-kind-${entry.kind}`}
              data-testid="timeline-item"
              data-kind={entry.kind}
              data-type={entry.type}
            >
              <span className="timeline-dot" aria-hidden="true" />
              <div className="timeline-body">
                <div className="timeline-head">
                  <span className="timeline-kind">{entry.kind}</span>
                  {entry.at > 0 && <span className="timeline-time">{formatClock(entry.at)}</span>}
                </div>
                <p className="timeline-text">{entry.text}</p>
              </div>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}

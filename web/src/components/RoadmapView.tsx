import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Circle,
  Clock,
  ListChecks,
  Pencil,
  Plus,
  RotateCcw,
  Trash2,
  X,
} from "lucide-react";
import {
  type RoadmapChange,
  type RoadmapCompletion,
  type RoadmapItem,
  type RoadmapStatus,
  type Room,
  type ThemeMode,
} from "../types/domain";
import { api } from "../api/client";
import { mentionIndex } from "../mentions";
import { MarkdownRenderer } from "./MarkdownRenderer";

const EMPTY_MENTION_INDEX = mentionIndex([]);
const EMPTY_RECIPIENTS: readonly string[] = [];

interface RoadmapViewProps {
  room: Room;
  theme: ThemeMode;
  authorName?: string;
  update?: RoadmapItem[];
  reloadNonce?: number;
  onNotify: (msg: string) => void;
}

interface UndoBannerState {
  id: string;
  title: string;
  completedAt: string;
}

const UNDO_WINDOW_MS = 5000;

const NEXT_STATUS: Record<RoadmapStatus, RoadmapStatus> = {
  pending: "in_progress",
  in_progress: "done",
  done: "pending",
};

const STATUS_LABEL: Record<RoadmapStatus, string> = {
  pending: "Pending",
  in_progress: "In progress",
  done: "Done",
};

function isArchivedItem(item: RoadmapItem): boolean {
  return item.status === "done" || Boolean(item.archived_at);
}

function formatRoadmapTimestamp(iso: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString([], {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function formatCompletionDate(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso.slice(0, 10);
  }
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function completionSortTime(item: RoadmapItem): number {
  const iso = item.completed_at ?? item.archived_at ?? "";
  if (!iso) return -1;
  const ts = Date.parse(iso);
  return Number.isNaN(ts) ? -1 : ts;
}

function getCompletionRecords(item: RoadmapItem): RoadmapCompletion[] {
  if (item.completions && item.completions.length > 0) {
    return item.completions;
  }
  if (item.completed_at) {
    return [{ completed_at: item.completed_at, completed_by: item.updated_by }];
  }
  if (item.status === "done") {
    return [{ unknown_date: true }];
  }
  return [];
}

export const RoadmapView: React.FC<RoadmapViewProps> = ({
  room,
  theme,
  authorName,
  update,
  reloadNonce = 0,
  onNotify,
}) => {
  const [items, setItems] = useState<RoadmapItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const versionRef = useRef(0);
  const initialLoadedRef = useRef(false);

  const [showAdd, setShowAdd] = useState(false);
  const [addPhase, setAddPhase] = useState("");
  const [addTitle, setAddTitle] = useState("");
  const [addDetails, setAddDetails] = useState("");
  const [addStatus, setAddStatus] = useState<RoadmapStatus>("pending");

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editPhase, setEditPhase] = useState("");
  const [editTitle, setEditTitle] = useState("");
  const [editDetails, setEditDetails] = useState("");
  const [editStatus, setEditStatus] = useState<RoadmapStatus>("pending");

  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [archivedExpanded, setArchivedExpanded] = useState(false);
  const [undoState, setUndoState] = useState<UndoBannerState | null>(null);
  const undoTimerRef = useRef<number | null>(null);

  const clearUndoTimer = useCallback(() => {
    if (undoTimerRef.current !== null) {
      window.clearTimeout(undoTimerRef.current);
      undoTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    return () => {
      clearUndoTimer();
    };
  }, [clearUndoTimer]);

  useEffect(() => {
    clearUndoTimer();
    setUndoState(null);
    setArchivedExpanded(false);
  }, [room.slug, clearUndoTimer]);

  useEffect(() => {
    let cancelled = false;
    const loadVersion = ++versionRef.current;
    if (!initialLoadedRef.current) {
      setLoading(true);
    }
    setError("");
    void api
      .roadmap(room.slug)
      .then((list) => {
        if (!cancelled && versionRef.current === loadVersion) {
          initialLoadedRef.current = true;
          setItems(list);
          setLoading(false);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled && versionRef.current === loadVersion) {
          setError(err instanceof Error ? err.message : "Failed to load roadmap");
          setLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [room.slug, reloadNonce]);

  useEffect(() => {
    if (update) {
      versionRef.current += 1;
      initialLoadedRef.current = true;
      setItems(update);
      setLoading(false);
    }
  }, [update]);

  const applyChanges = useCallback(
    async (changes: RoadmapChange[]): Promise<RoadmapItem[] | null> => {
      if (busy || room.archived) return null;
      const reqVersion = versionRef.current;
      setBusy(true);
      setError("");
      try {
        const next = await api.updateRoadmap(room.slug, changes, {
          author_name: authorName,
        });
        if (versionRef.current === reqVersion) {
          versionRef.current += 1;
          initialLoadedRef.current = true;
          setItems(next);
        }
        return next;
      } catch (err: unknown) {
        const msg = err instanceof Error ? err.message : "Failed to update roadmap";
        setError(msg);
        onNotify(msg);
        return null;
      } finally {
        setBusy(false);
      }
    },
    [authorName, busy, onNotify, room.archived, room.slug],
  );

  const activeItems = useMemo(
    () => items.filter((it) => !isArchivedItem(it)),
    [items],
  );

  const archivedItems = useMemo(() => {
    const list = items.filter(isArchivedItem);
    list.sort((a, b) => {
      const diff = completionSortTime(b) - completionSortTime(a);
      if (diff !== 0) return diff;
      return a.position - b.position;
    });
    return list;
  }, [items]);

  const phases = useMemo(() => {
    const order: string[] = [];
    const groups = new Map<string, { rawPhase: string; items: RoadmapItem[] }>();
    for (const item of activeItems) {
      const label = item.phase || "General";
      let entry = groups.get(label);
      if (!entry) {
        entry = { rawPhase: item.phase, items: [] };
        groups.set(label, entry);
        order.push(label);
      }
      entry.items.push(item);
    }
    return order.map((name) => {
      const group = groups.get(name)!;
      return {
        name,
        rawPhase: group.rawPhase,
        items: group.items,
      };
    });
  }, [activeItems]);

  const doneCount = archivedItems.length;
  const progressPct = items.length > 0 ? Math.round((doneCount / items.length) * 100) : 0;

  const armUndoBanner = useCallback(
    (itemId: string, updatedList: RoadmapItem[] | null) => {
      const saved = updatedList?.find((it) => it.id === itemId);
      if (!saved?.completed_at) return;
      clearUndoTimer();
      const target: UndoBannerState = {
        id: saved.id,
        title: saved.title,
        completedAt: saved.completed_at,
      };
      setUndoState(target);
      undoTimerRef.current = window.setTimeout(() => {
        setUndoState((cur) =>
          cur && cur.id === target.id && cur.completedAt === target.completedAt
            ? null
            : cur,
        );
        undoTimerRef.current = null;
      }, UNDO_WINDOW_MS);
    },
    [clearUndoTimer],
  );

  const openAddForm = (initialPhase = "") => {
    setEditingId(null);
    setConfirmDeleteId(null);
    setAddPhase(initialPhase);
    setAddTitle("");
    setAddDetails("");
    setAddStatus("pending");
    setShowAdd(true);
  };

  const handleAddSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const title = addTitle.trim();
    if (!title) return;
    const next = await applyChanges([
      {
        op: "add",
        phase: addPhase.trim(),
        title,
        details: addDetails.trim(),
        status: addStatus,
      },
    ]);
    if (next) {
      setShowAdd(false);
      setAddTitle("");
      setAddDetails("");
    }
  };

  const handleCycleStatus = async (item: RoadmapItem) => {
    if (isArchivedItem(item)) return;
    const nextStatus = NEXT_STATUS[item.status] ?? "pending";
    const updated = await applyChanges([{ op: "update", id: item.id, status: nextStatus }]);
    if (nextStatus === "done") {
      armUndoBanner(item.id, updated);
    }
  };

  const handleUndo = async () => {
    if (!undoState) return;
    const target = undoState;
    clearUndoTimer();
    setUndoState(null);
    await applyChanges([
      {
        op: "undo",
        id: target.id,
        expected_completed_at: target.completedAt,
      },
    ]);
  };

  const handleReopen = async (item: RoadmapItem) => {
    if (undoState?.id === item.id) {
      clearUndoTimer();
      setUndoState(null);
    }
    await applyChanges([{ op: "reopen", id: item.id, status: "pending" }]);
  };

  const startEdit = (item: RoadmapItem) => {
    if (isArchivedItem(item)) return;
    setShowAdd(false);
    setConfirmDeleteId(null);
    setEditingId(item.id);
    setEditPhase(item.phase);
    setEditTitle(item.title);
    setEditDetails(item.details ?? "");
    setEditStatus(item.status);
  };

  const handleEditSubmit = async (e: React.FormEvent, id: string) => {
    e.preventDefault();
    const title = editTitle.trim();
    if (!title) return;
    const next = await applyChanges([
      {
        op: "update",
        id,
        phase: editPhase.trim(),
        title,
        details: editDetails.trim(),
        status: editStatus,
      },
    ]);
    if (next) {
      setEditingId(null);
      if (editStatus === "done") {
        armUndoBanner(id, next);
      }
    }
  };

  const handleRemove = async (id: string) => {
    const next = await applyChanges([{ op: "remove", id }]);
    if (next) {
      if (confirmDeleteId === id) setConfirmDeleteId(null);
      if (expandedId === id) setExpandedId(null);
      if (undoState?.id === id) {
        clearUndoTimer();
        setUndoState(null);
      }
    }
  };

  const renderStatusIcon = (status: RoadmapStatus) => {
    if (status === "done") return <CheckCircle2 size={16} />;
    if (status === "in_progress") return <Clock size={16} />;
    return <Circle size={16} />;
  };

  return (
    <section className="roadmap-view" aria-label={`Roadmap for #${room.slug}`}>
      <div className="roadmap-bar">
        <div className="roadmap-bar-summary">
          <ListChecks size={15} className="roadmap-bar-icon" />
          <span className="roadmap-bar-count tabular">
            {doneCount} / {items.length} done
          </span>
          <div className="roadmap-progress" aria-label={`${progressPct}% complete`}>
            <div
              className="roadmap-progress-fill"
              style={{ width: `${progressPct}%` }}
            />
          </div>
        </div>
        {!room.archived && (
          <button
            type="button"
            className="btn btn-primary"
            disabled={busy}
            onClick={() => openAddForm("")}
          >
            <Plus size={13} />
            <span>Add item</span>
          </button>
        )}
      </div>

      {error && (
        <div className="roadmap-error" role="alert">
          {error}
        </div>
      )}

      {undoState && !room.archived && (
        <div className="roadmap-undo-banner" role="status" aria-live="polite">
          <span className="roadmap-undo-text">
            已归档「{undoState.title}」
          </span>
          <div className="roadmap-undo-actions">
            <button
              type="button"
              className="btn btn-primary roadmap-undo-btn"
              disabled={busy}
              onClick={() => void handleUndo()}
            >
              <RotateCcw size={12} />
              <span>撤销</span>
            </button>
            <button
              type="button"
              className="icon-btn"
              onClick={() => {
                clearUndoTimer();
                setUndoState(null);
              }}
              aria-label="Dismiss undo banner"
              title="Dismiss"
            >
              <X size={13} />
            </button>
          </div>
        </div>
      )}

      {showAdd && !room.archived && (
        <form className="roadmap-form" onSubmit={(e) => void handleAddSubmit(e)}>
          <div className="roadmap-form-grid">
            <input
              type="text"
              className="input"
              value={addPhase}
              disabled={busy}
              onChange={(e) => setAddPhase(e.target.value)}
              placeholder="Phase (e.g. Phase 1: Foundation)"
              maxLength={80}
              aria-label="Roadmap item phase"
            />
            <select
              className="input"
              value={addStatus}
              disabled={busy}
              onChange={(e) => setAddStatus(e.target.value as RoadmapStatus)}
              aria-label="Roadmap item initial status"
            >
              <option value="pending">Pending</option>
              <option value="in_progress">In progress</option>
              <option value="done">Done</option>
            </select>
            <input
              type="text"
              className="input roadmap-form-title"
              value={addTitle}
              disabled={busy}
              onChange={(e) => setAddTitle(e.target.value)}
              placeholder="Item title..."
              maxLength={200}
              required
              autoFocus
              aria-label="Roadmap item title"
            />
          </div>
          <textarea
            className="textarea"
            rows={2}
            value={addDetails}
            disabled={busy}
            onChange={(e) => setAddDetails(e.target.value)}
            placeholder="Optional acceptance criteria or context..."
            maxLength={4000}
            aria-label="Roadmap item details"
          />
          <div className="roadmap-form-actions">
            <button type="button" className="btn" disabled={busy} onClick={() => setShowAdd(false)}>
              <X size={13} />
              <span>Cancel</span>
            </button>
            <button type="submit" className="btn btn-primary" disabled={busy || !addTitle.trim()}>
              <Check size={13} />
              <span>{busy ? "Adding..." : "Add item"}</span>
            </button>
          </div>
        </form>
      )}

      {loading ? (
        <div className="roadmap-empty">Loading roadmap...</div>
      ) : items.length === 0 ? (
        <div className="roadmap-empty">
          <div className="roadmap-empty-title">No roadmap items yet</div>
          <div className="roadmap-empty-sub">
            Organize milestones across phases and track progress with your agents in real time.
          </div>
        </div>
      ) : (
        <>
          {phases.length > 0 ? (
            <div className="roadmap-phases">
              {phases.map((group) => (
                <div key={group.name} className="roadmap-phase">
                  <div className="roadmap-phase-head">
                    <div className="roadmap-phase-title-wrap">
                      <h3 className="roadmap-phase-title">{group.name}</h3>
                      <span className="roadmap-phase-count tabular">
                        {group.items.length}
                      </span>
                    </div>
                    {!room.archived && (
                      <button
                        type="button"
                        className="btn-ghost roadmap-phase-add"
                        disabled={busy}
                        onClick={() => openAddForm(group.rawPhase)}
                      >
                        <Plus size={12} />
                        <span>Add to {group.name}</span>
                      </button>
                    )}
                  </div>

                  <div className="roadmap-list">
                    {group.items.map((item) => {
                      const isExpanded = expandedId === item.id;
                      const isEditing = editingId === item.id;
                      const isConfirmDelete = confirmDeleteId === item.id;
                      const completionRecords = getCompletionRecords(item);

                      if (isEditing) {
                        return (
                          <form
                            key={item.id}
                            className="roadmap-form roadmap-item-edit"
                            onSubmit={(e) => void handleEditSubmit(e, item.id)}
                          >
                            <div className="roadmap-form-grid">
                              <input
                                type="text"
                                className="input"
                                value={editPhase}
                                disabled={busy}
                                onChange={(e) => setEditPhase(e.target.value)}
                                placeholder="Phase"
                                maxLength={80}
                                aria-label="Edit phase"
                              />
                              <select
                                className="input"
                                value={editStatus}
                                disabled={busy}
                                onChange={(e) => setEditStatus(e.target.value as RoadmapStatus)}
                                aria-label="Edit status"
                              >
                                <option value="pending">Pending</option>
                                <option value="in_progress">In progress</option>
                                <option value="done">Done</option>
                              </select>
                              <input
                                type="text"
                                className="input roadmap-form-title"
                                value={editTitle}
                                disabled={busy}
                                onChange={(e) => setEditTitle(e.target.value)}
                                placeholder="Item title..."
                                maxLength={200}
                                required
                                autoFocus
                                aria-label="Edit title"
                              />
                            </div>
                            <textarea
                              className="textarea"
                              rows={2}
                              value={editDetails}
                              disabled={busy}
                              onChange={(e) => setEditDetails(e.target.value)}
                              placeholder="Details..."
                              maxLength={4000}
                              aria-label="Edit details"
                            />
                            <div className="roadmap-form-actions">
                              <button
                                type="button"
                                className="btn"
                                disabled={busy}
                                onClick={() => setEditingId(null)}
                              >
                                <X size={13} />
                                <span>Cancel</span>
                              </button>
                              <button
                                type="submit"
                                className="btn btn-primary"
                                disabled={busy || !editTitle.trim()}
                              >
                                <Check size={13} />
                                <span>Save</span>
                              </button>
                            </div>
                          </form>
                        );
                      }

                      return (
                        <div
                          key={item.id}
                          className={`roadmap-item status-${item.status}`}
                          data-roadmap-id={item.id}
                        >
                          <div className="roadmap-item-row">
                            <button
                              type="button"
                              className={`roadmap-status-btn status-${item.status}`}
                              disabled={busy || room.archived}
                              onClick={() => void handleCycleStatus(item)}
                              title={`${STATUS_LABEL[item.status]} — click to advance`}
                              aria-label={`Status ${STATUS_LABEL[item.status]} for ${item.title}`}
                            >
                              {renderStatusIcon(item.status)}
                            </button>

                            <button
                              type="button"
                              className="roadmap-item-trigger"
                              onClick={() =>
                                setExpandedId((cur) => (cur === item.id ? null : item.id))
                              }
                              aria-expanded={isExpanded}
                            >
                              <span className="roadmap-item-title">{item.title}</span>
                              {(item.rework_count ?? 0) > 0 && (
                                <span className="roadmap-rework-badge tabular">
                                  重做 ×{item.rework_count}
                                </span>
                              )}
                              {item.details && !isExpanded && (
                                <span className="roadmap-item-preview">{item.details}</span>
                              )}
                            </button>

                            {!room.archived && (
                              <div className="roadmap-item-actions">
                                {isConfirmDelete ? (
                                  <div className="roadmap-delete-confirm">
                                    <button
                                      type="button"
                                      className="btn btn-danger roadmap-confirm-btn"
                                      disabled={busy}
                                      onClick={() => void handleRemove(item.id)}
                                    >
                                      确认删除
                                    </button>
                                    <button
                                      type="button"
                                      className="btn roadmap-confirm-btn"
                                      disabled={busy}
                                      onClick={() => setConfirmDeleteId(null)}
                                    >
                                      取消
                                    </button>
                                  </div>
                                ) : (
                                  <>
                                    <button
                                      type="button"
                                      className="icon-btn"
                                      disabled={busy}
                                      onClick={() => startEdit(item)}
                                      title="Edit item"
                                      aria-label={`Edit ${item.title}`}
                                    >
                                      <Pencil size={13} />
                                    </button>
                                    <button
                                      type="button"
                                      className="icon-btn"
                                      disabled={busy}
                                      onClick={() => setConfirmDeleteId(item.id)}
                                      title="Remove item"
                                      aria-label={`Remove ${item.title}`}
                                    >
                                      <Trash2 size={13} />
                                    </button>
                                  </>
                                )}
                              </div>
                            )}
                          </div>

                          {isExpanded && (
                            <div className="roadmap-item-details">
                              {item.details ? (
                                <div className="roadmap-item-details-body">
                                  <MarkdownRenderer
                                    content={item.details}
                                    theme={theme}
                                    names={EMPTY_MENTION_INDEX}
                                    recipients={EMPTY_RECIPIENTS}
                                  />
                                </div>
                              ) : (
                                <div className="roadmap-item-details-empty">No details provided.</div>
                              )}
                              <div className="roadmap-item-meta">
                                <span>ID: {item.id}</span>
                                <span>Status: {STATUS_LABEL[item.status]}</span>
                                {(item.rework_count ?? 0) > 0 && (
                                  <span>重做次数: {item.rework_count}</span>
                                )}
                                {item.updated_by && <span>Updated by {item.updated_by}</span>}
                                {item.updated_at && (
                                  <span>{formatRoadmapTimestamp(item.updated_at)}</span>
                                )}
                              </div>
                              {completionRecords.length > 0 && (
                                <div className="roadmap-history">
                                  <div className="roadmap-history-title">
                                    完成记录 ({completionRecords.length})
                                  </div>
                                  <div className="roadmap-history-list">
                                    {completionRecords.map((comp, idx) => (
                                      <div
                                        key={`${item.id}-comp-${idx}`}
                                        className="roadmap-history-item"
                                      >
                                        <span className="tabular">#{idx + 1}</span>
                                        <span>
                                          {comp.unknown_date || !comp.completed_at
                                            ? "日期未知"
                                            : `${formatCompletionDate(comp.completed_at)} (${formatRoadmapTimestamp(comp.completed_at)})`}
                                        </span>
                                        {comp.completed_by && (
                                          <span className="roadmap-history-by">
                                            {comp.completed_by}
                                          </span>
                                        )}
                                      </div>
                                    ))}
                                  </div>
                                </div>
                              )}
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <div className="roadmap-active-empty">
              All roadmap items are currently completed and archived below.
            </div>
          )}

          {archivedItems.length > 0 && (
            <div className="roadmap-archive">
              <button
                type="button"
                className="roadmap-archive-toggle"
                aria-expanded={archivedExpanded}
                onClick={() => setArchivedExpanded((v) => !v)}
              >
                {archivedExpanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                <span className="roadmap-archive-label">
                  Archive · 已完成 ({archivedItems.length})
                </span>
              </button>

              {archivedExpanded && (
                <div className="roadmap-list roadmap-archive-list">
                  {archivedItems.map((item) => {
                    const isExpanded = expandedId === item.id;
                    const completionRecords = getCompletionRecords(item);
                    const dateLabel = item.completed_at
                      ? `完成于 ${formatCompletionDate(item.completed_at)}`
                      : "日期未知";
                    return (
                      <div
                        key={item.id}
                        className="roadmap-item status-done roadmap-item-archived"
                        data-roadmap-id={item.id}
                      >
                        <div className="roadmap-item-row">
                          <button
                            type="button"
                            className="roadmap-status-btn status-done"
                            disabled
                            title="Completed (archived)"
                            aria-label={`Archived completed item ${item.title}`}
                          >
                            {renderStatusIcon("done")}
                          </button>

                          <button
                            type="button"
                            className="roadmap-item-trigger"
                            onClick={() =>
                              setExpandedId((cur) => (cur === item.id ? null : item.id))
                            }
                            aria-expanded={isExpanded}
                          >
                            <span className="roadmap-item-title">{item.title}</span>
                            <span className="roadmap-phase-pill">
                              {item.phase || "General"}
                            </span>
                            <span className="roadmap-date-badge tabular">{dateLabel}</span>
                            {(item.rework_count ?? 0) > 0 && (
                              <span className="roadmap-rework-badge tabular">
                                重做 ×{item.rework_count}
                              </span>
                            )}
                          </button>

                          {!room.archived && (
                            <div className="roadmap-item-actions">
                              <button
                                type="button"
                                className="btn roadmap-reopen-btn"
                                disabled={busy}
                                onClick={() => void handleReopen(item)}
                                title="Reopen to pending and increment rework count"
                              >
                                <RotateCcw size={12} />
                                <span>拉回重做</span>
                              </button>
                            </div>
                          )}
                        </div>

                        {isExpanded && (
                          <div className="roadmap-item-details">
                            {item.details ? (
                              <div className="roadmap-item-details-body">
                                <MarkdownRenderer
                                  content={item.details}
                                  theme={theme}
                                  names={EMPTY_MENTION_INDEX}
                                  recipients={EMPTY_RECIPIENTS}
                                />
                              </div>
                            ) : (
                              <div className="roadmap-item-details-empty">No details provided.</div>
                            )}
                            <div className="roadmap-item-meta">
                              <span>ID: {item.id}</span>
                              <span>Phase: {item.phase || "General"}</span>
                              <span>Status: Archived Done</span>
                              {(item.rework_count ?? 0) > 0 && (
                                <span>重做次数: {item.rework_count}</span>
                              )}
                              {item.updated_by && <span>Updated by {item.updated_by}</span>}
                            </div>
                            {completionRecords.length > 0 && (
                              <div className="roadmap-history">
                                <div className="roadmap-history-title">
                                  完成记录 ({completionRecords.length})
                                </div>
                                <div className="roadmap-history-list">
                                  {completionRecords.map((comp, idx) => (
                                    <div
                                      key={`${item.id}-comp-${idx}`}
                                      className="roadmap-history-item"
                                    >
                                      <span className="tabular">#{idx + 1}</span>
                                      <span>
                                        {comp.unknown_date || !comp.completed_at
                                          ? "日期未知"
                                          : `${formatCompletionDate(comp.completed_at)} (${formatRoadmapTimestamp(comp.completed_at)})`}
                                      </span>
                                      {comp.completed_by && (
                                        <span className="roadmap-history-by">
                                          {comp.completed_by}
                                        </span>
                                      )}
                                    </div>
                                  ))}
                                </div>
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}
        </>
      )}
    </section>
  );
};

import React, { useCallback, useEffect, useRef, useState } from "react";
import { AlertTriangle, CheckCircle2, Download, RefreshCw, RotateCcw, X } from "lucide-react";
import { api } from "../api/client";
import { useBackdropDismiss } from "../hooks/useBackdropDismiss";
import {
  ACTIVE_UPDATE_PHASES,
  type UpdateInfo,
  type UpdatePhase,
  canInstallUpdate,
  formatBytes,
  observeUpdate,
  parseUpdateInfo,
} from "../updateState";

interface UpdateModalProps {
  onClose: () => void;
  onStatus?: (info: UpdateInfo) => void;
}

const PHASE_LABEL: Record<UpdatePhase, string> = {
  loading: "正在读取更新状态...",
  idle: "就绪",
  checking: "正在检查更新...",
  downloading: "正在下载更新包...",
  verifying: "正在校验文件完整性...",
  installing: "正在安装新版本...",
  restarting: "正在重启 Hub...",
  reconnecting: "正在等待新版本启动...",
  updated: "已更新并重启完成",
  rolled_back: "新版本启动失败，已自动回滚",
  failed: "更新失败",
  offline: "无法连接到 Hub",
};

export const UpdateModal: React.FC<UpdateModalProps> = ({ onClose, onStatus }) => {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [phase, setPhase] = useState<UpdatePhase>("loading");
  const [message, setMessage] = useState("");
  const targetRef = useRef<{ id: string; startedAt: number } | null>(null);
  const backdrop = useBackdropDismiss(onClose);

  const applyStatus = useCallback(
    (raw: unknown) => {
      const parsed = parseUpdateInfo(raw);
      setInfo(parsed);
      onStatus?.(parsed);
      const target = targetRef.current;
      const nextPhase = observeUpdate(parsed, target?.id, target?.startedAt);
      setPhase(nextPhase);
      if (parsed.error) {
        setMessage(parsed.error);
      } else if (nextPhase === "rolled_back" || nextPhase === "failed") {
        setMessage(parsed.last_result?.error || "请检查网络或重试。");
      } else if (nextPhase === "updated") {
        setMessage(`已切换至 ${parsed.current.version}。`);
        targetRef.current = null;
      } else {
        setMessage("");
      }
      return parsed;
    },
    [onStatus],
  );

  const loadStatus = useCallback(async () => {
    try {
      const raw = await api.getUpdates();
      applyStatus(raw);
    } catch (err) {
      setPhase(targetRef.current ? "reconnecting" : "offline");
      setMessage(err instanceof Error ? err.message : "读取更新状态失败。");
    }
  }, [applyStatus]);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  useEffect(() => {
    if (!ACTIVE_UPDATE_PHASES.has(phase) && phase !== "reconnecting") return;
    if (phase === "checking") return;
    const timer = window.setInterval(() => {
      void loadStatus();
    }, 1500);
    return () => window.clearInterval(timer);
  }, [phase, loadStatus]);

  const handleCheck = async () => {
    setPhase("checking");
    setMessage("");
    try {
      const raw = await api.checkUpdates();
      applyStatus(raw);
    } catch (err) {
      setPhase("failed");
      setMessage(err instanceof Error ? err.message : "检查更新失败。");
    }
  };

  const handleApply = async () => {
    if (!info?.latest || !canInstallUpdate(info)) return;
    const targetID = info.latest.build_id;
    targetRef.current = { id: targetID, startedAt: Date.now() };
    setPhase("downloading");
    setMessage("");
    try {
      const raw = await api.applyUpdate(targetID);
      applyStatus(raw);
    } catch (err) {
      targetRef.current = null;
      setPhase("failed");
      setMessage(err instanceof Error ? err.message : "启动更新失败。");
    }
  };

  const isBusy = ACTIVE_UPDATE_PHASES.has(phase) || phase === "loading";
  const progress = info?.progress;
  const pct =
    progress && progress.total > 0
      ? Math.min(100, Math.round((progress.done / progress.total) * 100))
      : null;

  return (
    <div className="modal-backdrop" {...backdrop}>
      <div className="modal-card update-modal" role="dialog" aria-modal="true" aria-labelledby="update-modal-title">
        <div className="modal-head">
          <h2 id="update-modal-title">
            <Download size={16} />
            <span>应用更新</span>
          </h2>
          <button type="button" className="icon-btn" onClick={onClose} aria-label="Close update dialog">
            <X size={16} />
          </button>
        </div>

        <div className="modal-body update-modal-body">
          <div className="update-section">
            <div className="update-label">当前版本</div>
            <div className="update-meta-row">
              <strong>{info ? `v${info.current.version}` : "读取中..."}</strong>
              {info?.current.commit && <span className="mono">{info.current.commit.slice(0, 7)}</span>}
              {info?.current.build_id && (
                <span className="mono update-build-id" title={info.current.build_id}>
                  {info.current.build_id.slice(0, 12)}
                </span>
              )}
            </div>
            {info && !info.supported && info.reason && (
              <div className="update-notice info">
                <AlertTriangle size={14} />
                <span>{info.reason}</span>
              </div>
            )}
          </div>

          <div className="update-section">
            <div className="update-status-line">
              <span className="update-label">状态</span>
              <span className={`update-phase phase-${phase}`}>{PHASE_LABEL[phase]}</span>
            </div>
            {pct !== null && (phase === "downloading" || phase === "verifying") && (
              <div className="update-progress">
                <div className="update-progress-track">
                  <div className="update-progress-fill" style={{ width: `${pct}%` }} />
                </div>
                <span className="mono tabular">{pct}%</span>
              </div>
            )}
            {message && (
              <div
                className={
                  phase === "updated"
                    ? "update-notice ok"
                    : phase === "rolled_back" || phase === "failed" || phase === "offline"
                      ? "update-notice error"
                      : "update-notice info"
                }
              >
                {phase === "updated" ? (
                  <CheckCircle2 size={14} />
                ) : phase === "rolled_back" ? (
                  <RotateCcw size={14} />
                ) : (
                  <AlertTriangle size={14} />
                )}
                <span>{message}</span>
              </div>
            )}
          </div>

          {info?.latest && (
            <div className="update-section update-latest">
              <div className="update-status-line">
                <div className="update-label">
                  {info.available ? "发现新版本" : "最新发布版本"}
                </div>
                <span className="mono">
                  v{info.latest.version}
                  {info.latest.commit ? ` (${info.latest.commit.slice(0, 7)})` : ""}
                  {info.latest.size ? ` · ${formatBytes(info.latest.size)}` : ""}
                </span>
              </div>
              {info.latest.notes && (
                <pre className="update-notes">{info.latest.notes}</pre>
              )}
            </div>
          )}

          {info?.last_result && phase === "idle" && (
            <div className="update-section update-last-result">
              <span className="update-label">上次结果</span>
              <span className="mono">
                {info.last_result.status} · {info.last_result.to.slice(0, 12)}
              </span>
            </div>
          )}
        </div>

        <div className="modal-foot update-modal-foot">
          <button
            type="button"
            className="btn"
            disabled={!info?.supported || isBusy}
            onClick={() => void handleCheck()}
          >
            <RefreshCw size={14} />
            <span>检查更新</span>
          </button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={!canInstallUpdate(info) || isBusy}
            onClick={() => void handleApply()}
          >
            <Download size={14} />
            <span>立即更新并重启</span>
          </button>
        </div>
      </div>
    </div>
  );
};

import React, { useRef, useState } from "react";
import { ArrowDown, ArrowUp, GripVertical } from "lucide-react";
import { moveRankItem } from "../ranking";
import type { QuestionItem, QuestionResponse } from "../types/domain";
import "../styles/ranking.css";

interface RankOptionsProps {
  item: QuestionItem;
  order: string[];
  disabled: boolean;
  onChange: (order: string[]) => void;
}

export function RankOptions({ item, order, disabled, onChange }: RankOptionsProps) {
  const [announcement, announce] = useState("");
  const [hover, setHover] = useState(-1);
  const moving = useRef<number>(-1);
  const list = useRef<HTMLOListElement>(null);
  const options = new Map(item.options.map((o) => [o.id, o]));

  function move(from: number, to: number) {
    if (disabled || from === to || from < 0 || to < 0 || from >= order.length || to >= order.length) {
      return;
    }
    const ids = moveRankItem(order, from, to);
    const movedId = ids[to];
    onChange(ids);
    if (movedId !== undefined) {
      announce(`${options.get(movedId)?.label ?? movedId} 已移至第 ${to + 1} / ${ids.length} 位`);
    }
  }

  function target(x: number, y: number) {
    const row = document.elementFromPoint(x, y)?.closest<HTMLElement>("[data-rank]");
    return row && list.current?.contains(row) ? Number(row.dataset.rank) : -1;
  }

  function finish() {
    moving.current = -1;
    setHover(-1);
  }

  return (
    <div className="rank-control">
      <p>拖动左侧手柄或点击上下箭头调整顺序，排名越靠前优先级越高。</p>
      <ol className="rank-list" ref={list} aria-label={item.prompt}>
        {order.map((id, i) => {
          const option = options.get(id);
          if (!option) return null;
          return (
            <li key={id} data-rank={i} data-target={hover === i}>
              <span
                className="rank-handle"
                aria-hidden="true"
                onPointerDown={(e) => {
                  if (disabled || e.button !== 0 || !e.isPrimary) return;
                  moving.current = i;
                  e.currentTarget.setPointerCapture(e.pointerId);
                  setHover(i);
                }}
                onPointerMove={(e) => {
                  if (moving.current < 0 || !e.currentTarget.hasPointerCapture(e.pointerId)) return;
                  setHover(target(e.clientX, e.clientY));
                }}
                onPointerUp={(e) => {
                  if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
                  move(moving.current, target(e.clientX, e.clientY));
                  finish();
                }}
                onLostPointerCapture={finish}
                onPointerCancel={finish}
              >
                <GripVertical size={16} />
              </span>
              <span className="rank-position">{i + 1}</span>
              <span className="rank-label">
                <strong>{option.label}</strong>
                {option.description && <small>{option.description}</small>}
              </span>
              {([-1, 1] as const).map((delta) => {
                const up = delta < 0;
                const Icon = up ? ArrowUp : ArrowDown;
                const inactive = disabled || i + delta < 0 || i + delta >= order.length;
                return (
                  <button
                    type="button"
                    key={delta}
                    disabled={disabled}
                    aria-disabled={inactive}
                    aria-label={`Move ${option.label} ${up ? "up" : "down"}`}
                    onClick={() => move(i, i + delta)}
                  >
                    <Icon size={15} />
                  </button>
                );
              })}
            </li>
          );
        })}
      </ol>
      <span className="rank-announcement" role="status">
        {announcement}
      </span>
    </div>
  );
}

export function RankSummary({ item, answers }: { item: QuestionItem; answers: QuestionResponse[] }) {
  return (
    <div className="rank-summary">
      {answers.map((response, i) => {
        const labels = response.answers.find((a) => a.question_id === item.id)?.selected_labels;
        if (!labels) return null;
        return (
          <div key={`${response.respondent}-${i}`}>
            {answers.length > 1 && <strong>{response.respondent}</strong>}
            <ol>
              {labels.map((label, index) => (
                <li key={`${index}-${label}`}>{label}</li>
              ))}
            </ol>
          </div>
        );
      })}
    </div>
  );
}

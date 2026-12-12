const clock = new Intl.DateTimeFormat("zh-CN", {
  timeZone: "Asia/Shanghai", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23",
});

function time(value) {
  const date = new Date(value);
  return value && Number.isFinite(+date) ? clock.format(date) : "";
}

function campaignRow(record, game, fallback) {
  const won = !game && record?.status === "completed";
  const total = game?.chapter_count || record?.total_chapters || fallback || 0;
  const reached = game ? game.chapter : record?.best_chapter;
  const completed = won ? total : game ? (record?.status === "playing" ? record.completed_chapters : 0) : record?.best_completed_chapters;
  const stamp = time(record?.last_completed_at);
  const [state, text] = game ? ["live", "正在游玩"] : won ? ["done", "已通关"]
    : record?.status === "interrupted" ? ["paused", "游玩中断"]
    : record?.status === "skipped" ? ["skipped", "已跳过"]
    : record ? ["history", "游玩未结束"] : ["new", "未游玩"];
  const caption = won ? stamp || (total ? `共 ${total} 关` : "")
    : reached > 0 ? `${game ? "当前" : "最远"} ${reached} / ${total || "?"} 关` : total ? `共 ${total} 关` : "";
  return { state, text, caption, total, reached, completed: Math.max(0, Math.min(total, completed || 0)),
    name: game?.map_title || game?.campaign_first_map || record?.first_map, previous: won ? "" : stamp,
    detail: [game?.map, time(record?.last_played_at) && `最近游玩：${time(record.last_played_at)}`, stamp && `最近通关：${stamp}（北京时间）`].filter(Boolean).join("\n") };
}

export function playRows(id, entry, live, card) {
  const records = entry?.play_progress_available ? entry.play_progress || [] : [];
  const playing = live?.online && live.players > 0 && live.map_id === id;
  const first = playing && live.campaign_first_map?.toLowerCase();
  const current = first ? records.find(r => r.first_map.toLowerCase() === first)
    : records.length === 1 && !(card.campaigns?.length > 1) ? records[0] : undefined;
  const rows = [];
  if (playing) rows.push(campaignRow(current, live, card.chapter_count));
  for (const record of records) {
    if (playing && record === current) continue;
    rows.push(campaignRow(record, null, records.length === 1 ? card.chapter_count : 0));
  }
  if (!rows.length && entry?.play_progress_available) rows.push(campaignRow(null, null, card.chapter_count));
  return rows;
}

function renderRecord(element, row, named) {
  const record = element("span", "safehouse-play-record");
  record.dataset.play = row.state;
  record.title = row.detail;
  if (named && row.name) record.append(element("small", "safehouse-play-name", row.name));
  const head = element("span", "safehouse-play-head");
  head.append(element("span", "safehouse-play-state", row.text), element("small", "", row.caption));
  record.append(head);
  // Custom servers supply the count. Never build an unbounded DOM from it.
  if (Number.isInteger(row.total) && row.total > 0 && row.total <= 64) {
    const track = element("span", "safehouse-play-track");
    track.title = `已完成 ${row.completed} 关，共 ${row.total} 关`;
    track.setAttribute("role", "img");
    track.setAttribute("aria-label", track.title);
    for (let n = 1; n <= row.total; n++) {
      const segment = element("span");
      segment.dataset.step = n <= row.completed ? "done" : n === row.reached ? "current" : "pending";
      track.append(segment);
    }
    record.append(track);
  }
  if (row.previous) {
    const previous = element("span", "safehouse-play-head safehouse-play-previous");
    previous.append(element("span", "safehouse-play-state", "历史已通关"), element("small", "", row.previous));
    record.append(previous);
  }
  return record;
}

// Keep the download controls, expanded groups and scroll position intact during polls.
export function createPlayLabels(element) {
  const labels = new Map();
  let server, source, live, history = new Map();
  function paint(target, id) {
    const { node, card } = target;
    const rows = source === server ? playRows(id, history.get(id), live, card) : [];
    const key = JSON.stringify(rows);
    if (target.key === key) return;
    target.key = key;
    node.hidden = !rows.length;
    const count = Math.max(card.campaigns?.length || 0, rows.length);
    const children = rows.map(row => renderRecord(element, row, count > 1));
    if (count > 1 && rows.length) {
      const done = rows.filter(r => r.state === "done" || r.previous).length;
      children.unshift(element("small", "safehouse-play-summary", `已通关 ${done}/${count} 个战役`));
    }
    node.replaceChildren(...children);
  }
  return {
    reset(origin) { labels.clear(); server = origin; },
    attach(parent, file) {
      if (!file.id || file.retired || ["dependency", "shared"].includes(file.card.role)) return;
      const node = element("span", "safehouse-play-label");
      const target = { node, card: file.card };
      labels.set(file.id, target);
      paint(target, file.id);
      parent.append(node);
    },
    update(origin, status, data) {
      source = origin;
      live = status;
      history = new Map(data?.play_progress_available ? data.maps.map(item => [item.id, item]) : []);
      labels.forEach(paint);
    },
  };
}

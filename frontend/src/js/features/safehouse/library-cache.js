// Cache only public display fields. A cached catalog is never a sync plan.
const key = server => `safehouse.catalog.v1:${server}`;

export function saveLibrary({ server, items }) {
  try {
    const rows = items.map(({ id, title, size, workshop, author_name, chapter_count, campaigns, group_id, role, part, part_total, artwork }) =>
      ({ id, title, size, workshop, author_name, chapter_count, campaigns, group_id, role, part, part_total, artwork }));
    globalThis.window?.localStorage?.setItem(key(server), JSON.stringify({ time: Date.now(), rows }));
  } catch (error) {
    console.warn("地图清单未缓存", error);
  }
}

export function cachedLibrary(server) {
  try {
    const data = JSON.parse(globalThis.window?.localStorage?.getItem(key(server)) || "null");
    if (data && Date.now() - data.time < 7 * 86400000 && Array.isArray(data.rows) &&
        data.rows.every(row => typeof row?.id === "string" && (!row.campaigns || Array.isArray(row.campaigns)))) {
      return data.rows.map(row => ({ ...row, cover: "", thumbnail: "",
        artwork: /^\/map-covers\/[a-f0-9]{64}$/.test(row.artwork) ? row.artwork : "" }));
    }
  } catch (error) {
    console.warn("无法读取地图清单缓存", error);
  }
  return null;
}

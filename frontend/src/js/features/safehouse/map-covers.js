export function mapImage(element, source, fallback) {
  const image = element("img");
  image.alt = "";
  image.loading = "lazy";
  image.decoding = "async";
  image.referrerPolicy = "no-referrer";
  let retry = source && source !== fallback && fallback;
  image.addEventListener("error", () => {
    if (!retry) { image.hidden = true; return; }
    image.src = retry;
    retry = "";
  });
  image.src = source || fallback;
  return image;
}

// Use the same bounded thumbnail proxy as the Workshop browser. Artwork never
// holds up a map check, even when the Workshop API is offline.
export function createMapCovers(element, actions) {
  const cache = new Map();
  const waiting = new Map();
  let running = 0;
  const observer = typeof IntersectionObserver === "function" && actions.cover && new IntersectionObserver(entries => {
    for (const { target, isIntersecting } of entries) {
      if (isIntersecting) waiting.set(target, target.dataset.workshop);
      else waiting.delete(target);
    }
    pump();
  }, { rootMargin: "120px" });

  function pump() {
    while (running < 2 && waiting.size) {
      const [tile, id] = waiting.entries().next().value;
      waiting.delete(tile);
      observer.unobserve(tile);
      if (!tile.isConnected) continue;
      let request = cache.get(id);
      if (!request) {
        request = actions.cover(id).catch(() => {
          // Keep the map icon on a failed lookup; allow a later refresh to retry.
          setTimeout(() => cache.delete(id), 60000);
          return "";
        });
        cache.set(id, request);
      }
      running++;
      request.then(url => { if (url && tile.isConnected) tile.append(mapImage(element, url)); }).finally(() => { running--; pump(); });
    }
  }

  function create(card, retired) {
    const tile = element("span", "safehouse-cover");
    tile.append(actions.icon("folder"));
    if (card.cover || card.thumbnail) tile.append(mapImage(element, card.cover, card.thumbnail));
    else if (retired && observer && card.workshop) {
      tile.dataset.workshop = card.workshop;
      observer.observe(tile);
    }
    return tile;
  }
  return { create, clear() { if (observer) observer.disconnect(); waiting.clear(); } };
}

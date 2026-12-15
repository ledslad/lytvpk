const campaignCovers = new Map();
for (const chapters of [
  "c1m1_hotel c1m2_streets c1m3_mall c1m4_atrium",
  "c2m1_highway c2m2_fairgrounds c2m3_coaster c2m4_barns c2m5_concert",
  "c3m1_plankcountry c3m2_swamp c3m3_shantytown c3m4_plantation",
  "c4m1_milltown_a c4m2_sugarmill_a c4m3_sugarmill_b c4m4_milltown_b c4m5_milltown_escape",
  "c5m1_waterfront c5m2_park c5m3_cemetery c5m4_quarter c5m5_bridge",
  "c6m1_riverbank c6m2_bedlam c6m3_port",
  "c7m1_docks c7m2_barge c7m3_port",
  "c8m1_apartment c8m2_subway c8m3_sewers c8m4_interior c8m5_rooftop",
  "c9m1_alleys c9m2_lots",
  "c10m1_caves c10m2_drainage c10m3_ranchhouse c10m4_mainstreet c10m5_houseboat",
  "c11m1_greenhouse c11m2_offices c11m3_garage c11m4_terminal c11m5_runway",
  "c12m1_hilltop c12m2_traintunnel c12m3_bridge c12m4_barn c12m5_cornfield",
  "c13m1_alpinecreek c13m2_southpinestream c13m3_memorialbridge c13m4_cutthroatcreek",
  "c14m1_junkyard c14m2_lighthouse",
]) {
  const campaign = chapters.slice(0, chapters.indexOf("m"));
  for (const code of chapters.split(" ")) campaignCovers.set(code, `/campaigns/${campaign}.jpg`);
}

export function officialCover(code) {
  return campaignCovers.get(code?.toLowerCase());
}

// The last fully loaded image stays underneath the incoming cover. Only the
// latest request can promote its image or clear the card after a failure.
export function showScenery(element, output, source, fallback) {
  const { scenery, current } = output;
  const key = source || fallback;
  if (key === output.requested) return;
  output.requested = key;
  if (!key) {
    output.current = output.pending = null;
    scenery.replaceChildren();
    return;
  }
  if (current?.dataset.key === key) {
    output.pending = null;
    scenery.replaceChildren(current);
    return;
  }
  const next = mapImage(element, source, fallback);
  next.loading = "eager";
  next.dataset.key = key;
  next.dataset.ready = "false";
  output.pending = next;
  next.addEventListener("load", () => {
    if (output.pending !== next) return;
    output.current = next;
    output.pending = null;
    next.dataset.ready = "true";
    const finish = () => {
      if (output.current === next && !output.pending) scenery.replaceChildren(next);
    };
    if (!current || window.matchMedia("(prefers-reduced-motion: reduce)").matches) finish();
    else next.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 300, easing: "ease-out" }).finished.then(finish, finish);
  });
  next.addEventListener("error", () => {
    if (output.pending !== next || !next.hidden) return; // mapImage may be trying the fallback.
    output.requested = undefined;
    output.pending = output.current = null;
    scenery.replaceChildren();
  });
  if (current) scenery.replaceChildren(current, next);
  else scenery.replaceChildren(next);
}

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
    if (card.artwork) tile.append(mapImage(element, card.artwork));
    else if (card.cover || card.thumbnail) tile.append(mapImage(element, card.cover, card.thumbnail));
    else if (retired && observer && card.workshop) {
      tile.dataset.workshop = card.workshop;
      observer.observe(tile);
    }
    return tile;
  }
  return { create, clear() { if (observer) observer.disconnect(); waiting.clear(); } };
}

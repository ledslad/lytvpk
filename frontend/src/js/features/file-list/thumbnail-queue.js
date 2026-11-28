const MAX_ACTIVE = 2;
const SCROLL_PAUSE_MS = 75;

export function createThumbnailQueue() {
  const jobs = new WeakMap();
  const waiting = new Set();
  const displayed = new Set();
  let root;
  let observer;
  let active = 0;
  let scrollTimer;

  function onScroll() {
    clearTimeout(scrollTimer);
    scrollTimer = setTimeout(() => {
      scrollTimer = undefined;
      startVisibleJobs();
    }, SCROLL_PAUSE_MS);
  }

  function startVisibleJobs() {
    if (scrollTimer !== undefined) return;
    for (const target of waiting) {
      if (active === MAX_ACTIVE) break;
      const job = jobs.get(target);
      if (job.active) continue;
      job.active = true;
      const currentObserver = observer;
      active++;
      void runJob(target, job, currentObserver);
    }
  }

  async function runJob(target, job, currentObserver) {
    const stillVisible = () => observer === currentObserver && waiting.has(target);
    try {
      if (await job.load(stillVisible) && stillVisible()) {
        waiting.delete(target);
        displayed.add(target);
      }
    } finally {
      job.active = false;
      active--;
      startVisibleJobs();
    }
  }

  function setRoot(nextRoot) {
    root?.removeEventListener("scroll", onScroll);
    observer?.disconnect();
    clearTimeout(scrollTimer);
    scrollTimer = undefined;
    waiting.clear();
    for (const target of displayed) jobs.get(target).release();
    displayed.clear();
    root = nextRoot;
    observer = undefined;
    if (!root) return;
    observer = new IntersectionObserver((entries, source) => {
      if (source !== observer) return;
      for (const entry of entries) {
        const target = entry.target;
        if (entry.isIntersecting) {
          if (!displayed.has(target)) waiting.add(target);
        } else {
          waiting.delete(target);
          if (displayed.delete(target)) jobs.get(target).release();
        }
      }
      startVisibleJobs();
    }, { root, rootMargin: "72px 0px" });
    root.addEventListener("scroll", onScroll, { passive: true });
  }

  function observe(target, load, release) {
    jobs.set(target, { load, release, active: false });
    observer?.observe(target);
  }

  return { setRoot, observe };
}

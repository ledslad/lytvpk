const PAGE_SIZE = 15;

export function preferredProtectionRule(filename, workshopId) {
  const id = String(workshopId || "").trim();
  return /^\d+$/.test(id) && BigInt(id) >= 100000n && BigInt(id) <= 9223372036854775807n ? id : filename;
}

function node(tag, className = "", text = "") {
  const element = document.createElement(tag);
  element.className = className;
  element.textContent = text;
  return element;
}

function button(text, handler, className = "btn btn-secondary") {
  const element = node("button", className, text);
  element.type = "button";
  element.addEventListener("click", handler);
  return element;
}

function field(label, placeholder) {
  const input = node("input", "form-input");
  input.type = "search";
  input.placeholder = placeholder;
  input.spellcheck = false;
  input.setAttribute("aria-label", label);
  return input;
}

function ruleLabel(rule) {
  return /^\d+$/.test(rule) ? "按工坊 ID" : "按文件名";
}

export function createSyncProtectionPanel(services, onChange) {
  const panel = node("section", "safehouse-sync-protection");

  const body = node("div", "safehouse-protection-body");
  const help = node("p", "safehouse-protection-help", "同步时跳过这些 MOD 的下载、替换和清理。VPK 文件名可省略 .vpk。");

  const search = field("搜索保护名单", "搜索已保护条目");
  search.classList.add("safehouse-protection-search");
  search.addEventListener("input", () => { page = 1; render(); });

  const form = node("form", "safehouse-protection-toolbar");
  form.id = "safehouse-protection-form";
  const input = field("工坊 ID 或 VPK 文件名", "输入工坊 ID 或 VPK 文件名");
  input.id = "safehouse-protection-identifier";
  input.type = "text";
  input.required = true;
  input.autocomplete = "off";
  input.setAttribute("list", "safehouse-protection-local-files");
  const localFiles = node("datalist");
  localFiles.id = "safehouse-protection-local-files";
  const add = node("button", "btn btn-primary", "添加保护");
  add.type = "submit";
  add.disabled = true;
  form.append(input, add, localFiles);
  form.addEventListener("submit", submitRule);
  const choices = node("div", "safehouse-protection-matches");
  choices.setAttribute("aria-live", "polite");
  input.addEventListener("input", () => {
    clearChoices();
    feedback.textContent = "";
    add.disabled = pending || !input.value.trim();
  });

  const feedback = node("p", "safehouse-protection-feedback");
  feedback.setAttribute("role", "status");
  const list = node("ul", "safehouse-protection-list");
  list.setAttribute("aria-label", "已保护的文件和工坊项目");
  const empty = node("p", "safehouse-protection-empty");
  const footer = node("div", "safehouse-protection-footer");
  const count = node("span");
  count.setAttribute("aria-live", "polite");
  const pager = node("nav", "safehouse-protection-pagination");
  pager.setAttribute("aria-label", "保护名单分页");
  const previous = button("上一页", () => { page--; render(); });
  const position = node("span");
  const next = button("下一页", () => { page++; render(); });
  pager.append(previous, position, next);
  footer.append(count, pager);
  const savedList = node("div", "safehouse-protection-saved");
  savedList.append(search, list, empty, footer);
  body.append(help, form, choices, feedback, savedList);
  panel.append(body);

  let rules = [];
  let details = {};
  let page = 1;
  let pending = false;
  let choiceButtons = [];

  function setPending(value) {
    pending = value;
    input.disabled = value;
    add.disabled = value || !input.value.trim();
    for (const button of choiceButtons) button.disabled = value;
    render();
  }

  function clearChoices() {
    choices.replaceChildren();
    choiceButtons = [];
  }

  function render() {
    const query = search.value.trim().toLowerCase();
    const local = new Map();
    for (const file of services.getLocalProtectionFiles?.() ?? []) {
      local.set(file.name.toLowerCase(), file);
      if (file.workshopId && !local.has(file.workshopId)) local.set(file.workshopId, file);
    }
    const filtered = rules.filter((rule) => {
      const file = local.get(rule.toLowerCase());
      const detail = details[rule.toLowerCase()];
      return [rule, file?.name, file?.title, detail?.title, detail?.filename].some((term) => term?.toLowerCase().includes(query));
    });
    const pages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
    page = Math.min(Math.max(1, page), pages);
    list.replaceChildren();
    for (const rule of filtered.slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE)) {
      const row = node("li");
      const copy = node("div", "safehouse-protection-rule");
      const file = local.get(rule.toLowerCase());
      const detail = details[rule.toLowerCase()];
      const title = detail?.title || file?.title || rule;
      const filename = file?.name || detail?.filename;
      const metadata = [ruleLabel(rule), title === rule ? "" : rule, filename === rule ? "" : filename].filter(Boolean);
      copy.append(node("strong", "", title), node("span", "", metadata.join(" · ")));
      const remove = button("取消保护", () => save(rule, false), "btn btn-secondary safehouse-protection-remove");
      remove.disabled = pending;
      remove.setAttribute("aria-label", `取消保护 ${rule}`);
      row.append(copy, remove);
      list.append(row);
    }
    search.hidden = rules.length === 0;
    list.hidden = filtered.length === 0;
    empty.hidden = !list.hidden;
    empty.textContent = rules.length ? "没有符合搜索条件的条目" : "暂未添加保护文件";
    count.textContent = query ? `匹配 ${filtered.length} 条 · 共 ${rules.length} 条` : `共 ${rules.length} 条`;
    footer.hidden = filtered.length === 0;
    pager.hidden = pages === 1;
    previous.disabled = page === 1;
    next.disabled = page === pages;
    position.textContent = `${page} / ${pages}`;
  }

  async function refresh() {
    if (pending) return;
    localFiles.replaceChildren();
    for (const file of services.getLocalProtectionFiles?.() ?? []) {
      const option = node("option");
      option.value = preferredProtectionRule(file.name, file.workshopId);
      option.label = [file.title, file.name].filter(Boolean).join(" · ");
      localFiles.append(option);
    }
    await perform(async () => {
      const [savedRules, savedDetails] = await Promise.all([
        services.GetServerMapSyncProtectedFiles(), services.GetServerMapSyncProtectionDetails(),
      ]);
      rules = savedRules;
      details = savedDetails ?? {};
    });
  }

  async function submitRule(event) {
    event.preventDefault();
    const value = input.value.trim();
    if (pending || !value) return;
    clearChoices();
    await perform(async () => {
      const matches = await services.PreviewServerMapSyncProtection(value);
      if (matches.length === 1 && !/^\d+$/.test(matches[0].value)) {
        await updateRule(matches[0].value, true);
        return;
      }
      let workshopDetail;
      if (!isProtected(matches[0].value)) {
        try {
          workshopDetail = await services.LookupServerMapSyncProtectionWorkshop(matches[0].value);
        } catch {
          // The rule can still be saved explicitly when Steam details are unavailable.
        }
      }
      if (matches.length > 1) {
        choices.append(node("p", "safehouse-protection-help", "这个数字也对应本机 VPK 文件名，请选择保护方式。"));
      }
      for (const { value: rule, matches: files } of matches) {
        const row = node("div", "safehouse-protection-match");
        const copy = node("div", "safehouse-protection-rule");
        const exists = isProtected(rule);
        const isWorkshop = /^\d+$/.test(rule);
        const detail = isWorkshop ? workshopDetail : undefined;
        copy.append(node("strong", "", detail?.title || rule));
        const names = [detail?.title ? rule : "", detail?.filename, ...files.slice(0, 3)].filter(Boolean);
        if (names.length) copy.append(node("span", "", [...new Set(names)].join(" · ")));
        const missing = isWorkshop && !exists && !detail;
        if (missing) copy.append(node("span", "", "工坊项目查不到，可能已下架。仍要按此 ID 保存？"));
        const actionLabel = missing ? "仍然保存" : matches.length > 1 ? ruleLabel(rule) : "确认保存";
        const choice = button(exists ? "已保护" : actionLabel, () => save(rule, true, detail), isWorkshop ? "btn btn-primary" : "btn btn-secondary");
        choice.disabled = true;
        if (!exists) choiceButtons.push(choice);
        row.append(copy, choice);
        choices.append(row);
      }
      const cancel = button("取消", () => { clearChoices(); input.focus?.(); });
      cancel.disabled = true;
      choiceButtons.push(cancel);
      choices.append(cancel);
    });
    if (!body.hidden) {
      const focusTarget = choiceButtons[0] || input;
      focusTarget.focus?.();
    }
  }

  function isProtected(rule) {
    const key = rule.toLowerCase();
    return rules.some((existing) => existing.toLowerCase() === key);
  }

  async function updateRule(rule, protect, detail) {
    if (protect && isProtected(rule)) {
      feedback.textContent = `已保护 ${rule}`;
      return;
    }
    rules = await services.SetServerMapSyncProtectionRule(rule, protect, detail || {});
    clearChoices();
    if (protect) {
      if (detail) details[rule.toLowerCase()] = detail;
      input.value = "";
      search.value = "";
      page = Math.floor(rules.indexOf(rule) / PAGE_SIZE) + 1;
      feedback.textContent = `已添加 ${rule}`;
    } else {
      delete details[rule.toLowerCase()];
    }
    onChange(rules);
  }

  async function perform(action) {
    if (pending) return;
    feedback.textContent = "";
    feedback.dataset.state = "";
    setPending(true);
    try {
      await action();
    } catch (error) {
      feedback.dataset.state = "error";
      feedback.textContent = String(error?.message || error);
    } finally {
      setPending(false);
    }
  }

  function save(rule, protect, detail) {
    return perform(() => updateRule(rule, protect, detail));
  }

  render();
  return { panel, refresh };
}

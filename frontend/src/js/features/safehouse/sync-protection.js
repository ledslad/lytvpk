const PAGE_SIZE = 15;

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
  const toggle = button("本机保护白名单", togglePanel, "safehouse-protection-toggle");
  toggle.setAttribute("aria-expanded", "false");
  toggle.setAttribute("aria-controls", "safehouse-sync-protected-files");

  const body = node("div", "safehouse-protection-body");
  body.id = "safehouse-sync-protected-files";
  body.hidden = true;

  const search = field("搜索保护名单", "搜索文件名或工坊 ID");
  search.addEventListener("input", () => { page = 1; render(); });
  const openForm = button("添加保护", toggleForm, "btn btn-primary");
  openForm.setAttribute("aria-controls", "safehouse-protection-form");
  openForm.setAttribute("aria-expanded", "false");
  const toolbar = node("div", "safehouse-protection-toolbar");
  toolbar.append(search, openForm);

  const form = node("form", "safehouse-protection-form");
  form.id = "safehouse-protection-form";
  form.hidden = true;
  const label = node("label", "safehouse-field-label", "工坊 ID 或 VPK 文件名");
  label.htmlFor = "safehouse-protection-identifier";
  const input = field(label.textContent, "例如 3846650043 或 my-mod.vpk");
  input.id = label.htmlFor;
  input.required = true;
  input.setAttribute("list", "safehouse-protection-local-files");
  const localFiles = node("datalist");
  localFiles.id = "safehouse-protection-local-files";
  const previewButton = node("button", "btn btn-secondary", "查看匹配");
  previewButton.type = "submit";
  const fields = node("div", "safehouse-protection-toolbar");
  fields.append(input, previewButton);
  const preview = node("div", "safehouse-protection-matches");
  preview.setAttribute("aria-live", "polite");
  form.append(label, fields, localFiles, preview);
  form.addEventListener("submit", previewRule);
  input.addEventListener("input", () => {
    preview.replaceChildren();
    actions = [];
    feedback.textContent = "";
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
  body.append(toolbar, form, feedback, list, empty, footer);
  panel.append(toggle, body);

  let rules = [];
  let page = 1;
  let pending = false;
  let actions = [];

  function setPending(value) {
    pending = value;
    input.disabled = value;
    previewButton.disabled = value;
    openForm.disabled = value;
    for (const action of actions) action.disabled = value;
    render();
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
      return [rule, file?.name, file?.title].some((term) => term?.toLowerCase().includes(query));
    });
    const pages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
    page = Math.min(Math.max(1, page), pages);
    list.replaceChildren();
    for (const rule of filtered.slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE)) {
      const row = node("li");
      const copy = node("div", "safehouse-protection-rule");
      const file = local.get(rule.toLowerCase());
      const title = file?.title || rule;
      const metadata = [ruleLabel(rule), title === rule ? "" : rule, file?.name === rule ? "" : file?.name].filter(Boolean);
      copy.append(node("strong", "", title), node("span", "", metadata.join(" · ")));
      const remove = button("取消保护", () => save(rule, false), "btn btn-secondary safehouse-protection-remove");
      remove.disabled = pending;
      remove.setAttribute("aria-label", `取消保护 ${rule}`);
      row.append(copy, remove);
      list.append(row);
    }
    empty.hidden = filtered.length > 0;
    empty.textContent = rules.length ? "没有符合搜索条件的条目" : "暂未添加保护文件";
    count.textContent = query ? `匹配 ${filtered.length} 条 · 共 ${rules.length} 条` : `共 ${rules.length} 条`;
    pager.hidden = pages === 1;
    previous.disabled = page === 1;
    next.disabled = page === pages;
    position.textContent = `${page} / ${pages}`;
  }

  async function togglePanel() {
    body.hidden = !body.hidden;
    toggle.setAttribute("aria-expanded", String(!body.hidden));
    if (body.hidden || pending) return;
    feedback.textContent = "";
    setPending(true);
    try {
      rules = await services.GetServerMapSyncProtectedFiles();
    } catch (error) {
      feedback.textContent = String(error?.message || error);
    } finally {
      setPending(false);
    }
  }

  function toggleForm() {
    form.hidden = !form.hidden;
    openForm.setAttribute("aria-expanded", String(!form.hidden));
    if (form.hidden) return;
    localFiles.replaceChildren();
    for (const file of services.getLocalProtectionFiles?.() ?? []) {
      const option = node("option");
      option.value = file.name;
      option.label = file.title || file.name;
      localFiles.append(option);
    }
    input.focus?.();
  }

  async function previewRule(event) {
    event.preventDefault();
    if (pending || !input.value.trim()) return;
    feedback.textContent = "";
    preview.replaceChildren();
    actions = [];
    setPending(true);
    try {
      const matches = await services.PreviewServerMapSyncProtection(input.value);
      for (const result of matches) {
        const row = node("div", "safehouse-protection-match");
        const copy = node("div", "safehouse-protection-rule");
        const names = result.matches.slice(0, 3).join("、");
        const remainder = result.matches.length > 3 ? ` 等 ${result.matches.length} 个文件` : "";
        copy.append(
          node("strong", "", result.value),
          node("span", "", `${ruleLabel(result.value)} · ${names ? names + remainder : "当前目录未匹配，可先保存"}`),
        );
        const exists = rules.some((rule) => rule.toLowerCase() === result.value.toLowerCase());
        const add = button(exists ? "已保护" : "加入保护", () => save(result.value, true), "btn btn-primary");
        add.disabled = exists;
        if (!exists) actions.push(add);
        row.append(copy, add);
        preview.append(row);
      }
    } catch (error) {
      feedback.textContent = String(error?.message || error);
    } finally {
      setPending(false);
    }
  }

  async function save(rule, protect) {
    if (pending) return;
    feedback.textContent = "";
    setPending(true);
    try {
      rules = await services.SetServerMapSyncFileProtected(rule, protect);
      if (protect) {
        input.value = "";
        search.value = "";
        page = Math.floor(rules.indexOf(rule) / PAGE_SIZE) + 1;
        form.hidden = true;
        openForm.setAttribute("aria-expanded", "false");
      }
      preview.replaceChildren();
      actions = [];
      onChange();
    } catch (error) {
      feedback.textContent = String(error?.message || error);
    } finally {
      setPending(false);
    }
  }

  return panel;
}

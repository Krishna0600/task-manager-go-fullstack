const state = {
  tasks: [],
  total: 0,
  completedCount: 0,
  remainingCount: 0,
  inProgressCount: 0,
  filter: "all",
  editingId: null,
  search: "",
  sort: "manual",
  page: 1,
  pageSize: 20,
  searchTimer: null,
  loadSequence: 0,
  user: null,
  csrfToken: "",
  projects: [],
  projectId: null,
  activeProject: null,
  members: [],
  commentsByTask: {},
  expandedTaskId: null,
  notifications: [],
  unreadNotifications: 0,
  draggedTaskId: null,
  eventSource: null,
  inviteToken: new URLSearchParams(window.location.search).get("invite")
};

const elements = {
  form: document.querySelector("#task-form"),
  input: document.querySelector("#task-title"),
  message: document.querySelector("#form-message"),
  list: document.querySelector("#task-list"),
  total: document.querySelector("#total-count"),
  completed: document.querySelector("#completed-count"),
  remaining: document.querySelector("#remaining-count"),
  healthPill: document.querySelector("#health-pill"),
  healthText: document.querySelector("#health-text"),
  search: document.querySelector("#task-search"),
  sort: document.querySelector("#task-sort"),
  authPanel: document.querySelector("#auth-panel"),
  authForm: document.querySelector("#auth-form"),
  authTitle: document.querySelector("#auth-title"),
  authCopy: document.querySelector("#auth-copy"),
  authEmail: document.querySelector("#auth-email"),
  authPassword: document.querySelector("#auth-password"),
  authNameField: document.querySelector("#auth-name-field"),
  authName: document.querySelector("#auth-name"),
  authMessage: document.querySelector("#auth-message"),
  authSubmit: document.querySelector("#auth-submit"),
  authModeToggle: document.querySelector("#auth-mode-toggle"),
  accountBar: document.querySelector("#account-bar"),
  accountName: document.querySelector("#account-name"),
  logout: document.querySelector("#logout-button"),
  stats: document.querySelector(".stats-grid"),
  workspace: document.querySelector(".workspace"),
  projectToolbar: document.querySelector("#project-toolbar"),
  projectSelect: document.querySelector("#project-select"),
  projectForm: document.querySelector("#project-form"),
  projectName: document.querySelector("#project-name"),
  inviteToggle: document.querySelector("#invite-toggle"),
  invitePanel: document.querySelector("#invite-panel"),
  inviteForm: document.querySelector("#invite-form"),
  inviteEmail: document.querySelector("#invite-email"),
  inviteRole: document.querySelector("#invite-role"),
  inviteResult: document.querySelector("#invite-result"),
  activityToggle: document.querySelector("#activity-toggle"),
  activityPanel: document.querySelector("#activity-panel"),
  memberList: document.querySelector("#member-list"),
  activityList: document.querySelector("#activity-list"),
  exportButton: document.querySelector("#export-button"),
  importButton: document.querySelector("#import-button"),
  importFile: document.querySelector("#import-file"),
  description: document.querySelector("#task-description"),
  priority: document.querySelector("#task-priority"),
  due: document.querySelector("#task-due"),
  tags: document.querySelector("#task-tags"),
  paginationInfo: document.querySelector("#pagination-info"),
  previousPage: document.querySelector("#previous-page"),
  nextPage: document.querySelector("#next-page"),
  themeToggle: document.querySelector("#theme-toggle"),
  notificationsToggle: document.querySelector("#notifications-toggle"),
  notificationCount: document.querySelector("#notification-count"),
  notificationsPanel: document.querySelector("#notifications-panel"),
  notificationList: document.querySelector("#notification-list")
};

let authMode = "login";

async function request(url, options = {}) {
  const method = options.method || "GET";
  const headers = { ...(options.headers || {}) };
  if (options.body !== undefined && !headers["Content-Type"]) headers["Content-Type"] = "application/json";
  if (state.csrfToken && method !== "GET" && method !== "HEAD") headers["X-CSRF-Token"] = state.csrfToken;
  const response = await fetch(url, { credentials: "same-origin", ...options, headers });
  if (!response.ok) {
    const errorText = await response.text();
    let message = errorText;
    try { message = JSON.parse(errorText).error || errorText; } catch {}
    throw new Error(message || `Request failed (${response.status})`);
  }
  return response.status === 204 ? null : response.json();
}

function showMessage(message = "") { elements.message.textContent = message; }

function showUndo(task) {
  elements.message.innerHTML = `${escapeHtml(task.title)} deleted. <button class="text-button undo-button" type="button" data-task-id="${task.id}">Undo</button>`;
}

function showAuthMode() {
  const registering = authMode === "register";
  elements.authTitle.textContent = registering ? "Create your account" : "Sign in";
  elements.authCopy.textContent = registering ? "Your tasks are private to your account unless you share a project." : "Sign in to see and manage your tasks.";
  elements.authNameField.hidden = !registering;
  elements.authName.required = registering;
  elements.authPassword.autocomplete = registering ? "new-password" : "current-password";
  elements.authSubmit.textContent = registering ? "Create account" : "Sign in";
  elements.authModeToggle.textContent = registering ? "Already have an account? Sign in" : "Create an account";
}

function setAuthenticated(user) {
  state.user = user;
  state.csrfToken = user.csrf_token;
  elements.authPanel.hidden = true;
  elements.accountBar.hidden = false;
  elements.projectToolbar.hidden = false;
  elements.accountName.textContent = user.display_name;
  elements.stats.hidden = false;
  elements.workspace.hidden = false;
  applyProjectPermissions();
}

function setSignedOut() {
  state.user = null;
  state.csrfToken = "";
  state.projectId = null;
  state.activeProject = null;
  state.tasks = [];
  state.members = [];
  state.commentsByTask = {};
  state.notifications = [];
  state.unreadNotifications = 0;
  state.total = 0;
  state.completedCount = 0;
  state.remainingCount = 0;
  if (state.eventSource) state.eventSource.close();
  state.eventSource = null;
  elements.authPanel.hidden = false;
  elements.accountBar.hidden = true;
  elements.projectToolbar.hidden = true;
  elements.invitePanel.hidden = true;
  elements.activityPanel.hidden = true;
  elements.notificationsPanel.hidden = true;
  elements.notificationCount.textContent = "0";
  elements.notificationCount.hidden = true;
  elements.notificationList.replaceChildren();
  elements.stats.hidden = true;
  elements.workspace.hidden = true;
  render();
}

function escapeHtml(value = "") {
  return String(value).replace(/[&<>'"]/g, character => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", "'": "&#39;", '"': "&quot;"
  })[character]);
}

function currentProjectPath(suffix) {
  return `/api/projects/${state.projectId}/${suffix}`;
}

function dateTimeInputValue(value) {
  if (!value) return "";
  const date = new Date(value);
  date.setMinutes(date.getMinutes() - date.getTimezoneOffset());
  return date.toISOString().slice(0, 16);
}

function dateTimeFromInput(value) {
  return value ? new Date(value).toISOString() : "";
}

function formatDate(value) {
  if (!value) return "";
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(value));
}

function taskMarkup(task) {
  const isEditing = state.editingId === task.id;
  const canEdit = state.activeProject?.role !== "viewer";
  const canReorder = canEdit && state.sort === "manual";
  const tags = (task.tags || []).map(tag => `<span class="task-badge tag">${escapeHtml(tag)}</span>`).join("");
  const due = task.due_at ? `<span>Due ${escapeHtml(formatDate(task.due_at))}</span>` : "";
  const assignee = task.assigned_to ? `<span class="task-assignee">Assigned to ${escapeHtml(task.assignee_name || "project member")}</span>` : "";
  const details = `
    <div class="task-details">
      <p class="task-title">${escapeHtml(task.title)}</p>
      ${task.description ? `<p class="task-description">${escapeHtml(task.description)}</p>` : ""}
      <div class="task-meta">
        <span class="task-badge ${escapeHtml(task.priority)}">${escapeHtml(task.priority)}</span>
        <span class="task-badge">${escapeHtml(task.status.replace("_", " "))}</span>
        ${due}${tags}
        ${assignee}
      </div>
    </div>`;
  if (isEditing) {
    return `
      <article class="task-row editing ${task.completed ? "completed" : ""}" data-task-id="${task.id}">
        <button class="check-button" data-action="toggle" data-id="${task.id}" aria-label="Toggle completion"></button>
        <form class="edit-form" data-id="${task.id}">
          <input class="edit-input" name="title" maxlength="200" value="${escapeHtml(task.title)}" aria-label="Task title" required>
          <textarea name="description" maxlength="5000" aria-label="Description">${escapeHtml(task.description)}</textarea>
          <select name="status" aria-label="Task status">
            ${["todo", "in_progress", "done"].map(value => `<option value="${value}" ${task.status === value ? "selected" : ""}>${value.replace("_", " ")}</option>`).join("")}
          </select>
          <select name="priority" aria-label="Priority">
            ${["low", "normal", "high", "urgent"].map(value => `<option value="${value}" ${task.priority === value ? "selected" : ""}>${value}</option>`).join("")}
          </select>
          <input name="due_at" type="datetime-local" value="${dateTimeInputValue(task.due_at)}" aria-label="Due date">
          <input name="tags" maxlength="400" value="${escapeHtml((task.tags || []).join(", "))}" aria-label="Tags">
          <label class="assignment-control">Assignee
            <select name="assigned_to" aria-label="Task assignee">
              <option value="">Unassigned</option>
              ${state.members.map(member => `<option value="${member.user_id}" ${Number(task.assigned_to) === member.user_id ? "selected" : ""}>${escapeHtml(member.display_name)}</option>`).join("")}
            </select>
          </label>
          <button class="save-button" type="submit">Save</button>
          <button class="cancel-button" type="button" data-action="cancel-edit" data-id="${task.id}">Cancel</button>
        </form>
      </article>`;
  }
  return `
    <article class="task-row ${task.completed ? "completed" : ""}" data-task-id="${task.id}" ${canReorder ? 'draggable="true"' : ""}>
      ${canEdit ? `<button class="check-button" data-action="toggle" data-id="${task.id}" aria-label="Mark ${escapeHtml(task.title)} ${task.completed ? "open" : "complete"}"></button>` : ""}
      ${details}
      <button class="comments-toggle" data-action="comments" data-id="${task.id}" type="button">${state.commentsByTask[task.id]?.length ? `Comments (${state.commentsByTask[task.id].length})` : "Comments"}</button>
      ${canReorder ? `<button class="move-button" data-action="move-up" data-id="${task.id}" aria-label="Move task up" ${state.tasks[0]?.id === task.id ? "disabled" : ""}>↑</button>
        <button class="move-button" data-action="move-down" data-id="${task.id}" aria-label="Move task down" ${state.tasks.at(-1)?.id === task.id ? "disabled" : ""}>↓</button>` : ""}
      ${canEdit ? `<button class="edit-button" data-action="edit" data-id="${task.id}">Edit</button>
        <button class="delete-button" data-action="delete" data-id="${task.id}">Delete</button>` : ""}
      ${state.expandedTaskId === task.id ? `<section class="task-comments">
        <div class="comment-list">${state.commentsByTask[task.id] === undefined ? `<p class="empty-state">Loading comments...</p>` :
          (state.commentsByTask[task.id].map(comment => `<article class="comment-item"><strong>${escapeHtml(comment.author_name)}</strong><time>${escapeHtml(formatDate(comment.created_at))}</time><p>${escapeHtml(comment.body)}</p></article>`).join("") || `<p class="empty-state">No comments yet.</p>`)}</div>
        <form class="comment-form" data-task-id="${task.id}">
          <label class="sr-only" for="comment-${task.id}">Add a comment</label>
          <textarea id="comment-${task.id}" name="body" maxlength="5000" placeholder="Add a comment..." required></textarea>
          <button type="submit">Comment</button>
        </form>
      </section>` : ""}
    </article>`;
}

function render() {
  elements.total.textContent = state.total;
  elements.completed.textContent = state.completedCount;
  elements.remaining.textContent = state.remainingCount;
  if (state.tasks.length === 0) {
    elements.list.innerHTML = `<div class="empty-state">${state.total ? "No tasks match these filters." : "Your task list is clear. Add your first task above."}</div>`;
  } else {
    elements.list.innerHTML = state.tasks.map(taskMarkup).join("");
  }
  const totalPages = Math.max(1, Math.ceil(state.total / state.pageSize));
  elements.paginationInfo.textContent = `${state.total} task${state.total === 1 ? "" : "s"} · Page ${state.page} of ${totalPages}`;
  elements.previousPage.disabled = state.page <= 1;
  elements.nextPage.disabled = state.page >= totalPages;
  if (state.editingId !== null) {
    const input = elements.list.querySelector(".edit-input");
    if (input) {
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    }
  }
}

async function loadTasks() {
  if (!state.projectId) return;
  const sequence = ++state.loadSequence;
  const params = new URLSearchParams({ page: String(state.page), page_size: String(state.pageSize), sort: state.sort });
  if (state.search) params.set("search", state.search);
  if (state.filter !== "all") params.set("status", state.filter);
  try {
    elements.list.setAttribute("aria-busy", "true");
    const result = await request(`${currentProjectPath("tasks")}?${params}`);
    if (sequence !== state.loadSequence) return;
    state.tasks = result.items;
    state.total = result.total;
    state.completedCount = result.completed_count;
    state.remainingCount = result.remaining_count;
    state.inProgressCount = result.in_progress_count;
    render();
  } catch (error) {
    if (sequence === state.loadSequence) {
      elements.list.innerHTML = `<div class="empty-state">Could not load tasks.</div>`;
      showMessage(error.message);
    }
  } finally {
    elements.list.setAttribute("aria-busy", "false");
  }
}

async function loadProjects() {
  try {
    state.projects = await request("/api/projects");
    if (!state.projects.length) throw new Error("No project is available for this account.");
    if (!state.projects.some(project => project.id === Number(state.projectId))) state.projectId = state.projects[0].id;
    state.activeProject = state.projects.find(project => project.id === Number(state.projectId));
    elements.projectSelect.innerHTML = state.projects.map(project => {
      return `<option value="${project.id}">${escapeHtml(project.name)}${project.role === "owner" ? "" : ` (${escapeHtml(project.role)})`}</option>`;
    }).join("");
    elements.projectSelect.value = String(state.projectId);
    applyProjectPermissions();
    await loadProjectContent();
  } catch (error) {
    showMessage(error.message);
  }
}

function applyProjectPermissions() {
  const canEdit = state.activeProject?.role !== "viewer";
  elements.form.hidden = !canEdit;
  document.querySelector(".task-options").hidden = !canEdit;
  elements.inviteToggle.hidden = state.activeProject?.role !== "owner";
  elements.importButton.hidden = !canEdit;
}

async function loadProjectContent() {
  if (!state.projectId) return;
  state.page = 1;
  state.commentsByTask = {};
  state.expandedTaskId = null;
  await Promise.all([loadTasks(), loadMembers(), loadActivity()]);
  connectProjectEvents();
}

async function loadMembers() {
  if (!state.projectId) return;
  try {
    const members = await request(currentProjectPath("members"));
    state.members = members;
    elements.memberList.innerHTML = members.map(member => `
      <div class="member-item"><strong>${escapeHtml(member.display_name)}</strong>
        ${escapeHtml(member.email)} · ${escapeHtml(member.role)}
      </div>`).join("") || `<p class="empty-state">No project members.</p>`;
  } catch (error) { elements.memberList.textContent = error.message; }
}

async function loadNotifications() {
  if (!state.user) return;
  try {
    const result = await request("/api/notifications");
    state.notifications = result.items;
    state.unreadNotifications = result.unread_count;
    elements.notificationCount.textContent = String(result.unread_count);
    elements.notificationCount.hidden = result.unread_count === 0;
    elements.notificationList.innerHTML = result.items.map(item => `
      <article class="notification-item ${item.read_at ? "read" : "unread"}">
        <div><strong>${escapeHtml(item.message)}</strong><p>${escapeHtml(item.actor_name)} · ${escapeHtml(formatDate(item.created_at))}</p></div>
        <button class="secondary-button" type="button" data-notification-project="${item.project_id}" data-notification-task="${item.task_id}">Open project</button>
        ${item.read_at ? "" : `<button class="text-button" type="button" data-mark-read="${item.id}">Mark read</button>`}
      </article>`).join("") || `<p class="empty-state">No notifications yet.</p>`;
  } catch (error) { elements.notificationList.textContent = error.message; }
}

async function loadActivity() {
  if (!state.projectId || elements.activityPanel.hidden) return;
  try {
    const entries = await request(currentProjectPath("activity?page=1&page_size=20"));
    elements.activityList.innerHTML = entries.map(event => `
      <div class="activity-item">${escapeHtml(event.action)} ${escapeHtml(event.entity_type)}
        <time>${escapeHtml(formatDate(event.created_at))}</time>
      </div>`).join("") || `<p class="empty-state">No activity yet.</p>`;
  } catch (error) { elements.activityList.textContent = error.message; }
}

async function loadComments(taskID) {
  const projectID = state.projectId;
  try {
    const comments = await request(`${currentProjectPath("tasks")}/${taskID}/comments`);
    if (state.projectId !== projectID) return;
    state.commentsByTask[taskID] = comments;
  } catch (error) {
    if (state.projectId !== projectID) return;
    showMessage(error.message);
    state.commentsByTask[taskID] = [];
  }
  if (state.projectId === projectID && state.expandedTaskId === taskID) render();
}

function connectProjectEvents() {
  if (state.eventSource) state.eventSource.close();
  if (!state.projectId || !window.EventSource) return;
  state.eventSource = new EventSource(currentProjectPath("events"));
  state.eventSource.addEventListener("change", () => {
    loadTasks();
    loadActivity();
    loadNotifications();
  });
}

async function acceptPendingInvite() {
  if (!state.inviteToken) return;
  try {
    await request(`/api/invitations/${encodeURIComponent(state.inviteToken)}/accept`, { method: "POST", body: "{}" });
    state.inviteToken = null;
    window.history.replaceState({}, "", window.location.pathname);
    await loadProjects();
    showMessage("You joined the shared project.");
  } catch (error) {
    showMessage(error.message);
  }
}

async function checkHealth() {
  try {
    await request("/health");
    elements.healthPill.className = "health-pill online";
    elements.healthText.textContent = "API online";
  } catch {
    elements.healthPill.className = "health-pill offline";
    elements.healthText.textContent = "API offline";
  }
}

async function initializeAuth() {
  try {
    setAuthenticated(await request("/api/auth/me"));
    await loadNotifications();
    await loadProjects();
    await acceptPendingInvite();
  } catch {
    setSignedOut();
  }
}

elements.authModeToggle.addEventListener("click", () => {
  authMode = authMode === "login" ? "register" : "login";
  elements.authMessage.textContent = "";
  showAuthMode();
});

elements.authForm.addEventListener("submit", async event => {
  event.preventDefault();
  elements.authSubmit.disabled = true;
  elements.authMessage.textContent = "";
  const requestBody = {
    email: elements.authEmail.value.trim(),
    password: elements.authPassword.value,
    ...(authMode === "register" ? { display_name: elements.authName.value.trim() } : {})
  };
  try {
    setAuthenticated(await request(`/api/auth/${authMode}`, { method: "POST", body: JSON.stringify(requestBody) }));
    elements.authForm.reset();
    await loadNotifications();
    await loadProjects();
    await acceptPendingInvite();
  } catch (error) {
    elements.authMessage.textContent = error.message;
  } finally {
    elements.authSubmit.disabled = false;
  }
});

elements.logout.addEventListener("click", async () => {
  try {
    await request("/api/auth/logout", { method: "POST", body: "{}" });
    setSignedOut();
  } catch (error) { showMessage(error.message); }
});

elements.notificationsToggle.addEventListener("click", async () => {
  elements.notificationsPanel.hidden = !elements.notificationsPanel.hidden;
  if (!elements.notificationsPanel.hidden) await loadNotifications();
});

elements.notificationList.addEventListener("click", async event => {
  const markRead = event.target.closest("[data-mark-read]");
  if (markRead) {
    try {
      await request(`/api/notifications/${Number(markRead.dataset.markRead)}/read`, { method: "POST", body: "{}" });
      await loadNotifications();
    } catch (error) { showMessage(error.message); }
    return;
  }
  const openProject = event.target.closest("[data-notification-project]");
  if (openProject) {
    state.projectId = Number(openProject.dataset.notificationProject);
    await loadProjects();
    elements.notificationsPanel.hidden = true;
  }
});

elements.message.addEventListener("click", async event => {
  const button = event.target.closest(".undo-button");
  if (!button) return;
  button.disabled = true;
  try {
    await request(`${currentProjectPath("tasks")}/${Number(button.dataset.taskId)}/restore`, { method: "POST", body: "{}" });
    showMessage("Task restored.");
    await loadTasks();
  } catch (error) {
    showMessage(error.message);
  }
});

elements.projectSelect.addEventListener("change", async () => {
  state.projectId = Number(elements.projectSelect.value);
  await loadProjectContent();
});

elements.projectForm.addEventListener("submit", async event => {
  event.preventDefault();
  const button = elements.projectForm.querySelector("button");
  button.disabled = true;
  try {
    const project = await request("/api/projects", { method: "POST", body: JSON.stringify({
      name: elements.projectName.value.trim()
    }) });
    state.projectId = project.id;
    elements.projectForm.reset();
    await loadProjects();
  } catch (error) { showMessage(error.message); }
  finally { button.disabled = false; }
});

elements.inviteToggle.addEventListener("click", () => {
  elements.invitePanel.hidden = !elements.invitePanel.hidden;
  elements.inviteResult.textContent = "";
});

elements.inviteForm.addEventListener("submit", async event => {
  event.preventDefault();
  try {
    const invitation = await request(currentProjectPath("invitations"), {
      method: "POST",
      body: JSON.stringify({ email: elements.inviteEmail.value.trim(), role: elements.inviteRole.value })
    });
    const inviteURL = new URL("/", window.location.origin);
    inviteURL.searchParams.set("invite", invitation.token);
    elements.inviteResult.textContent = `Share this invite link with ${invitation.email}: ${inviteURL}`;
    elements.inviteForm.reset();
    await loadMembers();
  } catch (error) { elements.inviteResult.textContent = error.message; }
});

elements.activityToggle.addEventListener("click", async () => {
  elements.activityPanel.hidden = !elements.activityPanel.hidden;
  if (!elements.activityPanel.hidden) await Promise.all([loadMembers(), loadActivity()]);
});

elements.exportButton.addEventListener("click", async () => {
  try {
    const response = await fetch(currentProjectPath("export"), { credentials: "same-origin" });
    if (!response.ok) throw new Error(await response.text() || "Export failed.");
    const blob = await response.blob();
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = `taskmanager-project-${state.projectId}.json`;
    link.click();
    URL.revokeObjectURL(link.href);
  } catch (error) { showMessage(error.message); }
});

elements.importButton.addEventListener("click", () => elements.importFile.click());
elements.importFile.addEventListener("change", async () => {
  const file = elements.importFile.files[0];
  if (!file) return;
  try {
    const contents = JSON.parse(await file.text());
    const tasks = Array.isArray(contents) ? contents : contents.tasks;
    const result = await request(currentProjectPath("import"), { method: "POST", body: JSON.stringify({ tasks }) });
    showMessage(`Imported ${result.imported} tasks.`);
    await loadTasks();
  } catch (error) { showMessage(error.message); }
  finally { elements.importFile.value = ""; }
});

elements.form.addEventListener("submit", async event => {
  event.preventDefault();
  const title = elements.input.value.trim();
  if (!title) return;
  showMessage("");
  const submitButton = elements.form.querySelector("button[type='submit']");
  submitButton.disabled = true;
  const dueAt = dateTimeFromInput(elements.due.value);
  try {
    await request(currentProjectPath("tasks"), {
      method: "POST",
      body: JSON.stringify({
        title,
        description: elements.description.value.trim(),
        priority: elements.priority.value,
        due_at: dueAt,
        tags: elements.tags.value.split(",").map(tag => tag.trim()).filter(Boolean)
      })
    });
    elements.form.reset();
    elements.description.value = "";
    elements.priority.value = "normal";
    state.page = 1;
    await loadTasks();
  } catch (error) { showMessage(error.message); }
  finally { submitButton.disabled = false; elements.input.focus(); }
});

elements.list.addEventListener("click", async event => {
  const button = event.target.closest("button[data-action]");
  if (!button) return;
  const taskID = Number(button.dataset.id);
  const task = state.tasks.find(item => item.id === taskID);
  if (button.dataset.action === "move-up" || button.dataset.action === "move-down") {
    const ids = state.tasks.map(item => item.id);
    const currentIndex = ids.indexOf(taskID);
    const nextIndex = currentIndex + (button.dataset.action === "move-up" ? -1 : 1);
    if (currentIndex >= 0 && nextIndex >= 0 && nextIndex < ids.length) {
      [ids[currentIndex], ids[nextIndex]] = [ids[nextIndex], ids[currentIndex]];
      await reorderTasks(ids);
    }
    return;
  }
  if (button.dataset.action === "edit") {
    state.editingId = taskID;
    render();
    return;
  }
  if (button.dataset.action === "cancel-edit") {
    state.editingId = null;
    render();
    return;
  }
  if (button.dataset.action === "comments") {
    if (state.expandedTaskId === taskID) {
      state.expandedTaskId = null;
      render();
    } else {
      state.expandedTaskId = taskID;
      render();
      await loadComments(taskID);
    }
    return;
  }
  if (!task) return;
  try {
    if (button.dataset.action === "toggle") {
      await request(`${currentProjectPath("tasks")}/${task.id}`, {
        method: "PUT", body: JSON.stringify({ status: task.status === "done" ? "todo" : "done" })
      });
    }
    if (button.dataset.action === "delete") {
      if (!window.confirm(`Delete "${task.title}"?`)) return;
      await request(`${currentProjectPath("tasks")}/${task.id}`, { method: "DELETE" });
      if (state.editingId === task.id) state.editingId = null;
      await loadTasks();
      showUndo(task);
      return;
    }
    await loadTasks();
  } catch (error) { showMessage(error.message); }
});

async function reorderTasks(taskIDs) {
  try {
    await request(currentProjectPath("tasks/order"), { method: "POST", body: JSON.stringify({ task_ids: taskIDs }) });
    await loadTasks();
  } catch (error) {
    showMessage(error.message);
    await loadTasks();
  }
}

elements.list.addEventListener("dragstart", event => {
  const row = event.target.closest(".task-row[draggable='true']");
  if (!row) return;
  state.draggedTaskId = Number(row.dataset.taskId);
  row.classList.add("dragging");
  event.dataTransfer.effectAllowed = "move";
  event.dataTransfer.setData("text/plain", String(state.draggedTaskId));
});

elements.list.addEventListener("dragover", event => {
  const row = event.target.closest(".task-row[draggable='true']");
  if (!row) return;
  event.preventDefault();
  row.classList.add("drop-target");
});

elements.list.addEventListener("dragleave", event => {
  event.target.closest(".task-row")?.classList.remove("drop-target");
});

elements.list.addEventListener("drop", async event => {
  const row = event.target.closest(".task-row[draggable='true']");
  if (!row || state.draggedTaskId === null) return;
  event.preventDefault();
  const sourceIndex = state.tasks.findIndex(task => task.id === state.draggedTaskId);
  const targetIndex = state.tasks.findIndex(task => task.id === Number(row.dataset.taskId));
  if (sourceIndex < 0 || targetIndex < 0 || sourceIndex === targetIndex) return;
  const ids = state.tasks.map(task => task.id);
  const [moved] = ids.splice(sourceIndex, 1);
  ids.splice(targetIndex - (sourceIndex < targetIndex ? 1 : 0), 0, moved);
  state.draggedTaskId = null;
  await reorderTasks(ids);
});

elements.list.addEventListener("dragend", event => {
  event.target.closest(".task-row")?.classList.remove("dragging", "drop-target");
  state.draggedTaskId = null;
});

elements.list.addEventListener("submit", async event => {
  const commentForm = event.target.closest(".comment-form");
  if (commentForm) {
    event.preventDefault();
    const taskID = Number(commentForm.dataset.taskId);
    const submit = commentForm.querySelector("button[type='submit']");
    submit.disabled = true;
    try {
      await request(`${currentProjectPath("tasks")}/${taskID}/comments`, {
        method: "POST",
        body: JSON.stringify({ body: commentForm.elements.body.value.trim() })
      });
      await loadComments(taskID);
      await loadNotifications();
      commentForm.reset();
    } catch (error) { showMessage(error.message); }
    finally { submit.disabled = false; }
    return;
  }
  const form = event.target.closest(".edit-form");
  if (!form) return;
  event.preventDefault();
  const dueAt = dateTimeFromInput(form.elements.due_at.value);
  try {
    await request(`${currentProjectPath("tasks")}/${Number(form.dataset.id)}`, {
      method: "PUT",
      body: JSON.stringify({
        title: form.elements.title.value.trim(),
        description: form.elements.description.value.trim(),
        status: form.elements.status.value,
        priority: form.elements.priority.value,
        due_at: dueAt,
        tags: form.elements.tags.value.split(",").map(tag => tag.trim()).filter(Boolean),
        assigned_to: form.elements.assigned_to.value ? Number(form.elements.assigned_to.value) : null
      })
    });
    state.editingId = null;
    await loadTasks();
    await loadNotifications();
  } catch (error) { showMessage(error.message); }
});

document.querySelectorAll(".filter").forEach(button => button.addEventListener("click", () => {
  document.querySelectorAll(".filter").forEach(item => item.classList.remove("active"));
  button.classList.add("active");
  state.filter = button.dataset.filter;
  state.page = 1;
  loadTasks();
}));

elements.search.addEventListener("input", () => {
  state.search = elements.search.value.trim();
  state.page = 1;
  window.clearTimeout(state.searchTimer);
  state.searchTimer = window.setTimeout(loadTasks, 250);
});

elements.sort.addEventListener("change", () => {
  state.sort = elements.sort.value;
  state.page = 1;
  loadTasks();
});

elements.previousPage.addEventListener("click", () => {
  if (state.page > 1) { state.page--; loadTasks(); }
});

elements.nextPage.addEventListener("click", () => {
  if (state.page < Math.ceil(state.total / state.pageSize)) { state.page++; loadTasks(); }
});

elements.themeToggle.addEventListener("click", () => {
  const dark = document.documentElement.dataset.theme !== "dark";
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  elements.themeToggle.textContent = dark ? "Light mode" : "Dark mode";
  localStorage.setItem("taskmanager-theme", dark ? "dark" : "light");
});

document.addEventListener("keydown", event => {
  if (event.ctrlKey || event.metaKey || event.altKey || /^(INPUT|TEXTAREA|SELECT)$/.test(event.target.tagName) || event.target.isContentEditable) return;
  if (event.key === "/" && state.user) {
    event.preventDefault();
    elements.search.focus();
  } else if (event.key.toLowerCase() === "n" && state.user && !elements.form.hidden) {
    event.preventDefault();
    elements.input.focus();
  } else if (event.key === "Escape") {
    elements.invitePanel.hidden = true;
    elements.activityPanel.hidden = true;
  }
});

checkHealth();
showAuthMode();
const savedTheme = localStorage.getItem("taskmanager-theme");
if (savedTheme === "dark") {
  document.documentElement.dataset.theme = "dark";
  elements.themeToggle.textContent = "Light mode";
}
elements.sort.value = state.sort;
initializeAuth();

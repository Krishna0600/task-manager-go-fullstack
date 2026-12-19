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
  chatMessages: [],
  expandedTaskId: null,
  notifications: [],
  unreadNotifications: 0,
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
  projectLayout: document.querySelector("#project-layout"),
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
  inviteLinkRow: document.querySelector("#invite-link-row"),
  inviteLink: document.querySelector("#invite-link"),
  inviteCopyLink: document.querySelector("#invite-copy-link"),
  chatToggle: document.querySelector("#chat-toggle"),
  chatPanel: document.querySelector("#chat-panel"),
  chatClose: document.querySelector("#chat-close"),
  chatMessages: document.querySelector("#chat-messages"),
  chatForm: document.querySelector("#chat-form"),
  chatMessage: document.querySelector("#chat-message"),
  chatStatus: document.querySelector("#chat-status"),
  aboutToggle: document.querySelector("#about-toggle"),
  aboutDialog: document.querySelector("#about-dialog"),
  aboutClose: document.querySelector("#about-close"),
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
  notificationList: document.querySelector("#notification-list"),
  taskDetailDialog: document.querySelector("#task-detail-dialog"),
  taskDetailContent: document.querySelector("#task-detail-content"),
  taskDetailClose: document.querySelector("#task-detail-close")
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

function showUndo(task, projectID) {
  elements.message.innerHTML = `${escapeHtml(task.title)} deleted. <button class="text-button undo-button" type="button" data-task-id="${task.id}" data-project-id="${projectID}">Undo</button>`;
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
  elements.projectLayout.hidden = false;
  elements.projectToolbar.hidden = false;
  elements.chatToggle.hidden = false;
  elements.accountName.textContent = user.display_name;
  elements.stats.hidden = false;
  elements.workspace.hidden = false;
  applyProjectPermissions();
}

function setSignedOut() {
  state.user = null;
  state.expandedTaskId = null;
  state.editingId = null;
  if (elements.taskDetailDialog.open) elements.taskDetailDialog.close();
  state.csrfToken = "";
  state.projectId = null;
  state.activeProject = null;
  state.tasks = [];
  state.members = [];
  state.commentsByTask = {};
  state.chatMessages = [];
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
  elements.projectLayout.hidden = true;
  elements.chatToggle.hidden = true;
  elements.invitePanel.hidden = true;
  elements.chatPanel.hidden = true;
  elements.chatToggle.setAttribute("aria-expanded", "false");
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

function projectPath(projectID, suffix) {
  return `/api/projects/${projectID}/${suffix}`;
}

async function copyTextToClipboard(value) {
  if (!navigator.clipboard || typeof navigator.clipboard.writeText !== "function") return false;
  try {
    await navigator.clipboard.writeText(value);
    return true;
  } catch {
    return false;
  }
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

function taskPermissions(task) {
  const canWrite = state.activeProject?.role !== "viewer";
  const isCreator = Number(task.created_by) === Number(state.user?.id);
  const isAssignee = Number(task.assigned_to) === Number(state.user?.id);
  return {
    isCreator,
    canEditDetails: canWrite && isCreator && task.status !== "done",
    canChangeStatus: canWrite && task.status !== "done" && (isCreator || isAssignee)
  };
}

function taskMarkup(task) {
  const canWrite = state.activeProject?.role !== "viewer";
  const { canChangeStatus } = taskPermissions(task);
  const worker = task.status === "in_progress" && task.worker_name
    ? `<span class="task-card-person">Working: ${escapeHtml(task.worker_name)}</span>` : "";
  const completer = task.status === "done" && task.completer_name
    ? `<span class="task-card-person">Completed: ${escapeHtml(task.completer_name)}</span>` : "";
  const due = task.due_at
    ? `<span class="task-due">${escapeHtml(new Intl.DateTimeFormat(undefined, { dateStyle: "medium" }).format(new Date(task.due_at)))}</span>` : "";
  const canReorder = canWrite && state.sort === "manual";
  return `
    <article class="task-card ${task.status === "done" ? "completed" : ""}" data-task-id="${task.id}" tabindex="0" role="group" aria-label="Task: ${escapeHtml(task.title)}. Press Enter to open details.">
      <div class="task-card-topline">
        <span class="task-badge ${escapeHtml(task.priority)}">${escapeHtml(task.priority)}</span>
        ${!canChangeStatus
          ? `<span class="task-status">${escapeHtml(task.status.replace("_", " "))}</span>`
          : `<select class="card-status" data-action="status" data-id="${task.id}" aria-label="Move ${escapeHtml(task.title)}" title="Change task status">
            ${[["todo", "To do"], ["in_progress", "In progress"], ["done", "Done"]].map(([value, label]) => `<option value="${value}" ${task.status === value ? "selected" : ""}>${label}</option>`).join("")}
          </select>`}
      </div>
      <p class="task-title">${escapeHtml(task.title)}</p>
      <div class="task-card-meta">${due}${task.assigned_to ? `<span>Assigned: ${escapeHtml(task.assignee_name || "Project member")}</span>` : `<span>Unassigned</span>`}${worker}${completer}</div>
      ${canReorder ? `<div class="task-card-order">
        <button class="move-button" data-action="move-up" data-id="${task.id}" aria-label="Move ${escapeHtml(task.title)} earlier" ${state.tasks[0]?.id === task.id ? "disabled" : ""}>↑</button>
        <button class="move-button" data-action="move-down" data-id="${task.id}" aria-label="Move ${escapeHtml(task.title)} later" ${state.tasks.at(-1)?.id === task.id ? "disabled" : ""}>↓</button>
      </div>` : ""}
    </article>`;
}

function taskDetailMarkup(task) {
  const { isCreator, canEditDetails, canChangeStatus } = taskPermissions(task);
  const canReopen = state.activeProject?.role === "owner" && task.status === "done";
  const permissionNote = task.status === "done"
    ? `Completed tasks are locked. ${canReopen ? "Reopen this task to edit it." : "Only the project owner can reopen this task."}`
    : state.activeProject?.role === "viewer"
      ? "Your project role is read-only."
      : !isCreator
        ? "Only the task creator can edit details or assignment. Assignees can update status."
        : "";
  const comments = state.commentsByTask[task.id];
  const detail = (label, value) => `<div class="task-detail-field"><dt>${label}</dt><dd>${value || "—"}</dd></div>`;
  const editForm = state.editingId === task.id && canEditDetails ? `
    <form class="edit-form detail-edit-form" data-id="${task.id}">
      <label>Title <input class="edit-input" name="title" maxlength="200" value="${escapeHtml(task.title)}" required></label>
      <label>Description <textarea name="description" maxlength="5000">${escapeHtml(task.description)}</textarea></label>
      <label>Status <select name="status">${[["todo", "To do"], ["in_progress", "In progress"], ["done", "Done"]].map(([value, label]) => `<option value="${value}" ${task.status === value ? "selected" : ""}>${label}</option>`).join("")}</select></label>
      <label>Priority <select name="priority">${["low", "normal", "high", "urgent"].map(value => `<option value="${value}" ${task.priority === value ? "selected" : ""}>${value}</option>`).join("")}</select></label>
      <label>Due date (optional) <input name="due_at" type="datetime-local" value="${dateTimeInputValue(task.due_at)}"></label>
      <label>Tags <input name="tags" maxlength="400" value="${escapeHtml((task.tags || []).join(", "))}"></label>
      <label>Assignee <select name="assigned_to"><option value="">Unassigned</option>
        ${state.members.map(member => `<option value="${member.user_id}" ${Number(task.assigned_to) === member.user_id ? "selected" : ""}>${escapeHtml(member.display_name)}</option>`).join("")}
      </select></label>
      <div class="task-detail-actions"><button class="save-button" type="submit">Save changes</button><button class="cancel-button" type="button" data-action="cancel-edit" data-id="${task.id}">Cancel</button></div>
    </form>` : `
    <div class="task-detail-description">${escapeHtml(task.description || "No description provided.")}</div>
    <dl class="task-detail-grid">
      ${detail("Priority", escapeHtml(task.priority))}
      ${detail("Due date", task.due_at ? escapeHtml(formatDate(task.due_at)) : "No due date")}
      ${detail("Created by", escapeHtml(task.creator_name))}
      ${detail("Assigned to", escapeHtml(task.assigned_to ? task.assignee_name : "Unassigned"))}
      ${detail("Working on it", escapeHtml(task.worker_name))}
      ${detail("Completed by", escapeHtml(task.completer_name))}
      ${detail("Completed at", task.completed_at ? escapeHtml(formatDate(task.completed_at)) : "")}
      ${detail("Tags", escapeHtml((task.tags || []).join(", ")))}
    </dl>
    ${canChangeStatus && !isCreator ? `
      <form class="status-only-form" data-id="${task.id}">
        <label for="task-status-${task.id}">Update status</label>
        <select id="task-status-${task.id}" name="status">
          ${[["todo", "To do"], ["in_progress", "In progress"], ["done", "Done"]].map(([value, label]) => `<option value="${value}" ${task.status === value ? "selected" : ""}>${label}</option>`).join("")}
        </select>
        <button class="save-button" type="submit">Update status</button>
      </form>` : ""}
    <div class="task-detail-actions">
      ${canEditDetails ? `<button class="edit-button" type="button" data-action="edit" data-id="${task.id}">Edit task</button>` : ""}
      ${canReopen ? `<button class="reopen-button" type="button" data-action="reopen" data-id="${task.id}">Reopen task</button>` : ""}
      ${canEditDetails ? `<button class="delete-button" type="button" data-action="delete" data-id="${task.id}">Delete task</button>` : ""}
    </div>`;
  return `<section class="task-detail" data-task-id="${task.id}">
    <p class="eyebrow">${escapeHtml(task.status.replace("_", " "))} task</p>
    <h2 id="task-detail-title">${escapeHtml(task.title)}</h2>
    ${permissionNote ? `<p class="task-permission-note">${escapeHtml(permissionNote)}</p>` : ""}
    ${editForm}
    <section class="task-comments">
      <h3>Comments</h3>
      <div class="comment-list">${comments === undefined ? `<p class="empty-state">Loading comments...</p>` :
        (comments.map(comment => `<article class="comment-item"><strong>${escapeHtml(comment.author_name)}</strong><time>${escapeHtml(formatDate(comment.created_at))}</time><p>${escapeHtml(comment.body)}</p></article>`).join("") || `<p class="empty-state">No comments yet.</p>`)}</div>
      <form class="comment-form" data-task-id="${task.id}">
        <label for="comment-${task.id}">Add a comment</label>
        <textarea id="comment-${task.id}" name="body" maxlength="5000" placeholder="Add a comment..." required></textarea>
        <button type="submit">Comment</button>
      </form>
    </section>
  </section>`;
}

function renderTaskDetail() {
  const task = state.tasks.find(item => item.id === state.expandedTaskId);
  if (!task) {
    if (elements.taskDetailDialog.open) elements.taskDetailDialog.close();
    elements.taskDetailContent.replaceChildren();
    return;
  }
  elements.taskDetailContent.innerHTML = taskDetailMarkup(task);
  if (!elements.taskDetailDialog.open) elements.taskDetailDialog.showModal();
}

function render() {
  elements.total.textContent = state.total;
  elements.completed.textContent = state.completedCount;
  elements.remaining.textContent = state.remainingCount;
  for (const column of elements.list.querySelectorAll(".board-column")) {
    const status = column.dataset.status;
    const tasks = state.tasks.filter(task => task.status === status);
    column.querySelector(".column-count").textContent = String(tasks.length);
    column.querySelector(".board-column-tasks").innerHTML = tasks.map(taskMarkup).join("") ||
      `<p class="column-empty">${state.search || state.filter !== "all" ? "No matching tasks" : state.total ? "No tasks on this page" : status === "todo" ? "Nothing to do yet" : "No tasks here yet"}</p>`;
  }
  renderTaskDetail();
  if (state.activeProject) {
    document.querySelector("#project-title").textContent = state.activeProject.name;
    document.querySelector("#project-description").textContent = `${state.activeProject.role === "owner" ? "Owner" : `Shared with you · ${state.activeProject.role}`}`;
  }
  const totalPages = Math.max(1, Math.ceil(state.total / state.pageSize));
  elements.paginationInfo.textContent = `${state.total} task${state.total === 1 ? "" : "s"} · Page ${state.page} of ${totalPages}`;
  elements.previousPage.disabled = state.page <= 1;
  elements.nextPage.disabled = state.page >= totalPages;
  if (state.editingId !== null) {
    const input = elements.taskDetailContent.querySelector(".edit-input");
    if (input) {
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    }
  }
}

async function loadTasks() {
  if (!state.projectId) return;
  const projectID = state.projectId;
  const sequence = ++state.loadSequence;
  const params = new URLSearchParams({ page: String(state.page), page_size: String(state.pageSize), sort: state.sort });
  if (state.search) params.set("search", state.search);
  if (state.filter !== "all") params.set("status", state.filter);
  try {
    elements.list.setAttribute("aria-busy", "true");
    const result = await request(`${projectPath(projectID, "tasks")}?${params}`);
    if (sequence !== state.loadSequence || projectID !== state.projectId) return;
    state.tasks = result.items;
    state.total = result.total;
    state.completedCount = result.completed_count;
    state.remainingCount = result.remaining_count;
    state.inProgressCount = result.in_progress_count;
    render();
  } catch (error) {
    if (sequence === state.loadSequence && projectID === state.projectId) {
      state.tasks = [];
      render();
      showMessage(error.message);
    }
  } finally {
    if (sequence === state.loadSequence) elements.list.setAttribute("aria-busy", "false");
  }
}

async function loadProjects() {
  try {
    state.projects = await request("/api/projects");
    if (!state.projects.length) throw new Error("No project is available for this account.");
    if (!state.projects.some(project => project.id === Number(state.projectId))) state.projectId = state.projects[0].id;
    state.activeProject = state.projects.find(project => project.id === Number(state.projectId));
    renderProjectOptions();
    applyProjectPermissions();
    await loadProjectContent();
  } catch (error) {
    showMessage(error.message);
  }
}

function renderProjectOptions() {
  elements.projectSelect.innerHTML = state.projects.map(project =>
    `<option value="${project.id}">${escapeHtml(project.name)}${project.role === "owner" ? "" : ` (${escapeHtml(project.role)})`}</option>`
  ).join("");
  elements.projectSelect.value = String(state.projectId);
}

function applyProjectPermissions() {
  const canEdit = state.activeProject?.role !== "viewer";
  elements.form.hidden = !canEdit;
  document.querySelector(".task-options").hidden = !canEdit;
  elements.inviteToggle.hidden = state.activeProject?.role !== "owner";
  elements.importButton.hidden = !canEdit;
}

function resetProjectContent() {
  state.loadSequence++;
  state.page = 1;
  state.tasks = [];
  state.total = 0;
  state.completedCount = 0;
  state.remainingCount = 0;
  state.inProgressCount = 0;
  state.members = [];
  state.commentsByTask = {};
  state.chatMessages = [];
  state.expandedTaskId = null;
  state.editingId = null;
  if (state.eventSource) state.eventSource.close();
  state.eventSource = null;
  elements.invitePanel.hidden = true;
  elements.inviteResult.textContent = "";
  elements.inviteLinkRow.hidden = true;
  elements.inviteLink.value = "";
  elements.chatMessages.replaceChildren();
  elements.chatStatus.textContent = "";
  document.querySelector("#project-collaborators").replaceChildren();
  elements.memberList.textContent = "Loading project members…";
  elements.activityList.textContent = "Loading activity…";
  elements.list.setAttribute("aria-busy", "false");
  render();
}

async function loadProjectContent() {
  if (!state.projectId) return;
  state.activeProject = state.projects.find(project => project.id === Number(state.projectId)) || state.activeProject;
  if (!state.activeProject) {
    resetProjectContent();
    document.querySelector("#project-title").textContent = "Project unavailable";
    document.querySelector("#project-description").textContent = "This project is no longer available to your account.";
    showMessage("This project is no longer available.");
    return;
  }
  applyProjectPermissions();
  resetProjectContent();
  await Promise.all([loadTasks(), loadMembers(), loadActivity(), loadChat()]);
  connectProjectEvents();
}

async function selectProject(projectID) {
  state.projectId = Number(projectID);
  state.activeProject = state.projects.find(project => project.id === state.projectId) || null;
  elements.projectSelect.value = String(state.projectId);
  if (state.activeProject) applyProjectPermissions();
  await loadProjectContent();
}

async function loadMembers() {
  if (!state.projectId) return;
  const projectID = state.projectId;
  try {
    const members = await request(projectPath(projectID, "members"));
    if (projectID !== state.projectId) return;
    state.members = members;
    elements.memberList.innerHTML = members.map(member => `
      <div class="member-item"><strong>${escapeHtml(member.display_name)}</strong>
        ${escapeHtml(member.email)} · ${escapeHtml(member.role)}
      </div>`).join("") || `<p class="empty-state">No project members.</p>`;
    document.querySelector("#project-collaborators").innerHTML = members.slice(0, 5).map(member =>
      `<span class="collaborator-avatar" title="${escapeHtml(member.display_name)}" aria-label="${escapeHtml(member.display_name)}">${escapeHtml(member.display_name.trim().charAt(0).toUpperCase())}</span>`
    ).join("") + (members.length > 5 ? `<span class="collaborator-more">+${members.length - 5}</span>` : "");
  } catch (error) { if (projectID === state.projectId) elements.memberList.textContent = error.message; }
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
  const projectID = state.projectId;
  try {
    const entries = await request(`${projectPath(projectID, "activity")}?page=1&page_size=20`);
    if (projectID !== state.projectId) return;
    elements.activityList.innerHTML = entries.map(event => `
      <div class="activity-item">${escapeHtml(event.action)} ${escapeHtml(event.entity_type)}
        <time>${escapeHtml(formatDate(event.created_at))}</time>
      </div>`).join("") || `<p class="empty-state">No activity yet.</p>`;
  } catch (error) { if (projectID === state.projectId) elements.activityList.textContent = error.message; }
}

function renderChatMessages() {
  const messages = state.chatMessages.slice().reverse();
  elements.chatMessages.innerHTML = messages.map(message => `
    <article class="chat-message">
      <div class="chat-message-meta"><strong>${escapeHtml(message.author_name)}</strong><time>${escapeHtml(formatDate(message.created_at))}</time></div>
      <p>${escapeHtml(message.body)}</p>
    </article>`).join("") || `<p class="empty-state">No messages yet. Start the conversation.</p>`;
  elements.chatMessages.scrollTop = elements.chatMessages.scrollHeight;
}

async function loadChat() {
  if (!state.projectId) return;
  const projectID = state.projectId;
  try {
    elements.chatMessages.setAttribute("aria-busy", "true");
    const messages = await request(`${projectPath(projectID, "chat")}?page=1&page_size=100`);
    if (projectID !== state.projectId) return;
    state.chatMessages = messages;
    elements.chatStatus.textContent = "";
    renderChatMessages();
  } catch (error) {
    if (projectID === state.projectId) {
      state.chatMessages = [];
      renderChatMessages();
      elements.chatStatus.textContent = error.message;
    }
  } finally {
    if (projectID === state.projectId) elements.chatMessages.setAttribute("aria-busy", "false");
  }
}

async function loadComments(taskID) {
  const projectID = state.projectId;
  try {
    const comments = await request(`${projectPath(projectID, "tasks")}/${taskID}/comments`);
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
  const projectID = state.projectId;
  state.eventSource = new EventSource(projectPath(projectID, "events"));
  state.eventSource.addEventListener("change", event => {
    if (projectID !== state.projectId) return;
    let update;
    try { update = JSON.parse(event.data); } catch { return; }
    if (update.entity_type === "chat_message") {
      if (!elements.chatPanel.hidden) loadChat();
      return;
    }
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
    await selectProject(Number(openProject.dataset.notificationProject));
    elements.notificationsPanel.hidden = true;
  }
});

elements.message.addEventListener("click", async event => {
  const button = event.target.closest(".undo-button");
  if (!button) return;
  const projectID = Number(button.dataset.projectId);
  button.disabled = true;
  try {
    await request(`${projectPath(projectID, "tasks")}/${Number(button.dataset.taskId)}/restore`, { method: "POST", body: "{}" });
    if (state.projectId !== projectID) return;
    showMessage("Task restored.");
    await loadTasks();
  } catch (error) {
    showMessage(error.message);
  }
});

elements.projectSelect.addEventListener("change", async () => {
  await selectProject(Number(elements.projectSelect.value));
});

function setChatOpen(open, returnFocus = false) {
  elements.chatPanel.hidden = !open;
  elements.chatToggle.hidden = open || !state.user;
  elements.chatToggle.setAttribute("aria-expanded", String(open));
  if (open) {
    loadChat();
    elements.chatMessage.focus();
  } else if (returnFocus && state.user) {
    elements.chatToggle.focus();
  }
}

elements.chatToggle.addEventListener("click", () => setChatOpen(true));
elements.chatClose.addEventListener("click", () => setChatOpen(false, true));

elements.aboutToggle.addEventListener("click", () => {
  if (!elements.aboutDialog.open) elements.aboutDialog.showModal();
  elements.aboutToggle.setAttribute("aria-expanded", "true");
  elements.aboutClose.focus();
});
elements.aboutClose.addEventListener("click", () => elements.aboutDialog.close());
elements.aboutDialog.addEventListener("close", () => {
  elements.aboutToggle.setAttribute("aria-expanded", "false");
  elements.aboutToggle.focus();
});

document.addEventListener("keydown", event => {
  if (event.key === "Escape" && !elements.chatPanel.hidden) {
    event.preventDefault();
    setChatOpen(false, true);
  }
});

elements.chatForm.addEventListener("submit", async event => {
  event.preventDefault();
  const projectID = state.projectId;
  if (!projectID) return;
  const button = elements.chatForm.querySelector("button");
  button.disabled = true;
  elements.chatStatus.textContent = "";
  try {
    await request(projectPath(projectID, "chat"), {
      method: "POST",
      body: JSON.stringify({ body: elements.chatMessage.value })
    });
    if (state.projectId !== projectID) return;
    elements.chatForm.reset();
    await loadChat();
  } catch (error) {
    if (state.projectId === projectID) elements.chatStatus.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

elements.projectForm.addEventListener("submit", async event => {
  event.preventDefault();
  const button = elements.projectForm.querySelector("button");
  button.disabled = true;
  try {
    const project = await request("/api/projects", { method: "POST", body: JSON.stringify({
      name: elements.projectName.value.trim()
    }) });
    state.projects.push(project);
    renderProjectOptions();
    await selectProject(project.id);
    elements.projectForm.reset();
  } catch (error) { showMessage(error.message); }
  finally { button.disabled = false; }
});

elements.inviteToggle.addEventListener("click", () => {
  elements.invitePanel.hidden = !elements.invitePanel.hidden;
});

elements.inviteForm.addEventListener("submit", async event => {
  event.preventDefault();
  const projectID = state.projectId;
  elements.inviteResult.textContent = "";
  elements.inviteLinkRow.hidden = true;
  elements.inviteLink.value = "";
  try {
    const invitation = await request(projectPath(projectID, "invitations"), {
      method: "POST",
      body: JSON.stringify({ email: elements.inviteEmail.value.trim(), role: elements.inviteRole.value })
    });
    if (state.projectId !== projectID) return;
    const inviteURL = new URL("/", window.location.origin);
    inviteURL.searchParams.set("invite", invitation.token);
    elements.inviteResult.textContent = `Invitation link created for ${invitation.email}. Copy it or select the link below.`;
    elements.inviteLink.value = inviteURL.toString();
    elements.inviteLinkRow.hidden = false;
    elements.inviteForm.reset();
    await loadMembers();
  } catch (error) { elements.inviteResult.textContent = error.message; }
});

elements.inviteCopyLink.addEventListener("click", async () => {
  const copied = await copyTextToClipboard(elements.inviteLink.value);
  if (copied) {
    elements.inviteResult.textContent = "Invitation link copied.";
    return;
  }
  elements.inviteResult.textContent = "Could not copy automatically. Select the invitation link above and copy it manually.";
  elements.inviteLink.focus();
  elements.inviteLink.select();
});

elements.activityToggle.addEventListener("click", async () => {
  elements.activityPanel.hidden = !elements.activityPanel.hidden;
  if (!elements.activityPanel.hidden) await Promise.all([loadMembers(), loadActivity()]);
});

elements.exportButton.addEventListener("click", async () => {
  const projectID = state.projectId;
  try {
    const response = await fetch(projectPath(projectID, "export"), { credentials: "same-origin" });
    if (!response.ok) throw new Error(await response.text() || "Export failed.");
    const blob = await response.blob();
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = `taskmanager-project-${projectID}.json`;
    link.click();
    URL.revokeObjectURL(link.href);
  } catch (error) { showMessage(error.message); }
});

elements.importButton.addEventListener("click", () => elements.importFile.click());
elements.importFile.addEventListener("change", async () => {
  const file = elements.importFile.files[0];
  if (!file) return;
  const projectID = state.projectId;
  try {
    const contents = JSON.parse(await file.text());
    const tasks = Array.isArray(contents) ? contents : contents.tasks;
    const result = await request(projectPath(projectID, "import"), { method: "POST", body: JSON.stringify({ tasks }) });
    if (state.projectId !== projectID) return;
    showMessage(`Imported ${result.imported} tasks.`);
    await loadTasks();
  } catch (error) { showMessage(error.message); }
  finally { elements.importFile.value = ""; }
});

elements.form.addEventListener("submit", async event => {
  event.preventDefault();
  const projectID = state.projectId;
  const title = elements.input.value.trim();
  if (!title) return;
  showMessage("");
  const submitButton = elements.form.querySelector("button[type='submit']");
  submitButton.disabled = true;
  const dueAt = dateTimeFromInput(elements.due.value);
  try {
    await request(projectPath(projectID, "tasks"), {
      method: "POST",
      body: JSON.stringify({
        title,
        description: elements.description.value.trim(),
        priority: elements.priority.value,
        due_at: dueAt,
        tags: elements.tags.value.split(",").map(tag => tag.trim()).filter(Boolean)
      })
    });
    if (state.projectId !== projectID) return;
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
  if (!button) {
    const card = event.target.closest(".task-card[data-task-id]");
    if (card && !event.target.closest("select, input, textarea, button, a, form")) {
      state.expandedTaskId = Number(card.dataset.taskId);
      renderTaskDetail();
      await loadComments(state.expandedTaskId);
    }
    return;
  }
  const taskID = Number(button.dataset.id);
  const task = state.tasks.find(item => item.id === taskID);
  if (button.dataset.action === "move-up" || button.dataset.action === "move-down") {
    const ids = state.tasks.map(item => item.id);
    const currentIndex = ids.indexOf(taskID);
    const nextIndex = currentIndex + (button.dataset.action === "move-up" ? -1 : 1);
    if (currentIndex >= 0 && nextIndex >= 0 && nextIndex < ids.length) {
      [ids[currentIndex], ids[nextIndex]] = [ids[nextIndex], ids[currentIndex]];
      await reorderTasks(ids, state.projectId);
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
  if (!task) return;
  const projectID = state.projectId;
  try {
    if (button.dataset.action === "delete") {
      if (!window.confirm(`Delete "${task.title}"?`)) return;
      await request(`${projectPath(projectID, "tasks")}/${task.id}`, { method: "DELETE" });
      if (state.projectId !== projectID) return;
      if (state.editingId === task.id) state.editingId = null;
      if (state.expandedTaskId === task.id) {
        state.expandedTaskId = null;
        renderTaskDetail();
      }
      await loadTasks();
      if (state.projectId === projectID) showUndo(task, projectID);
      return;
    }
    await loadTasks();
  } catch (error) { showMessage(error.message); }
});

elements.list.addEventListener("keydown", event => {
  const card = event.target.closest(".task-card[data-task-id]");
  if (!card || event.target !== card || !["Enter", " "].includes(event.key)) return;
  event.preventDefault();
  state.expandedTaskId = Number(card.dataset.taskId);
  renderTaskDetail();
  loadComments(state.expandedTaskId);
});

elements.taskDetailClose.addEventListener("click", () => {
  elements.taskDetailDialog.close();
});
elements.taskDetailDialog.addEventListener("close", () => {
  state.expandedTaskId = null;
  state.editingId = null;
  elements.taskDetailContent.replaceChildren();
});

elements.taskDetailDialog.addEventListener("click", async event => {
  const button = event.target.closest("button[data-action]");
  if (!button) return;
  const taskID = Number(button.dataset.id);
  const task = state.tasks.find(item => item.id === taskID);
  if (!task) return;
  if (button.dataset.action === "edit") {
    state.editingId = taskID;
    renderTaskDetail();
    return;
  }
  if (button.dataset.action === "cancel-edit") {
    state.editingId = null;
    renderTaskDetail();
    return;
  }
  const projectID = state.projectId;
  try {
    if (button.dataset.action === "reopen") {
      button.disabled = true;
      await request(`${projectPath(projectID, "tasks")}/${taskID}/reopen`, { method: "POST", body: "{}" });
      if (state.projectId !== projectID) return;
      state.expandedTaskId = null;
      elements.taskDetailDialog.close();
      await loadTasks();
      await loadActivity();
      showMessage("Task reopened. It is editable again.");
      return;
    }
    if (button.dataset.action === "delete") {
      if (!window.confirm(`Delete "${task.title}"?`)) return;
      await request(`${projectPath(projectID, "tasks")}/${taskID}`, { method: "DELETE" });
      if (state.projectId !== projectID) return;
      state.expandedTaskId = null;
      state.editingId = null;
      elements.taskDetailDialog.close();
      await loadTasks();
      showUndo(task, projectID);
    }
  } catch (error) {
    showMessage(error.message);
    button.disabled = false;
  }
});

elements.taskDetailDialog.addEventListener("submit", async event => {
  const statusForm = event.target.closest(".status-only-form");
  if (statusForm) {
    event.preventDefault();
    const projectID = state.projectId;
    const taskID = Number(statusForm.dataset.id);
    const submit = statusForm.querySelector("button[type='submit']");
    submit.disabled = true;
    try {
      await request(`${projectPath(projectID, "tasks")}/${taskID}`, {
        method: "PUT",
        body: JSON.stringify({ status: statusForm.elements.status.value })
      });
      if (state.projectId === projectID) {
        await loadTasks();
        await loadActivity();
      }
    } catch (error) {
      showMessage(error.message);
    } finally { submit.disabled = false; }
    return;
  }
  const commentForm = event.target.closest(".comment-form");
  if (commentForm) {
    event.preventDefault();
    const projectID = state.projectId;
    const taskID = Number(commentForm.dataset.taskId);
    const submit = commentForm.querySelector("button[type='submit']");
    submit.disabled = true;
    try {
      await request(`${projectPath(projectID, "tasks")}/${taskID}/comments`, {
        method: "POST",
        body: JSON.stringify({ body: commentForm.elements.body.value.trim() })
      });
      if (state.projectId !== projectID) return;
      await loadComments(taskID);
      await loadNotifications();
      await loadActivity();
    } catch (error) { showMessage(error.message); }
    finally { submit.disabled = false; }
    return;
  }
  const form = event.target.closest(".edit-form");
  if (!form) return;
  event.preventDefault();
  const projectID = state.projectId;
  const taskID = Number(form.dataset.id);
  const dueAt = dateTimeFromInput(form.elements.due_at.value);
  try {
    await request(`${projectPath(projectID, "tasks")}/${taskID}`, {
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
    if (state.projectId !== projectID) return;
    state.editingId = null;
    await loadTasks();
    await loadNotifications();
    await loadActivity();
  } catch (error) { showMessage(error.message); }
});

async function reorderTasks(taskIDs, projectID) {
  try {
    await request(projectPath(projectID, "tasks/order"), { method: "POST", body: JSON.stringify({ task_ids: taskIDs }) });
    if (state.projectId === projectID) await loadTasks();
  } catch (error) {
    if (state.projectId === projectID) showMessage(error.message);
  }
}

elements.list.addEventListener("change", async event => {
  const select = event.target.closest("select[data-action='status']");
  if (!select) return;
  const projectID = state.projectId;
  const taskID = Number(select.dataset.id);
  const task = state.tasks.find(item => item.id === taskID);
  if (!task || select.value === task.status) return;
  select.disabled = true;
  try {
    await request(`${projectPath(projectID, "tasks")}/${taskID}`, {
      method: "PUT",
      body: JSON.stringify({ status: select.value })
    });
    if (state.projectId === projectID) await loadTasks();
  } catch (error) {
    if (state.projectId === projectID) {
      showMessage(error.message);
      select.value = task.status;
    }
  } finally {
    select.disabled = false;
  }
});

elements.list.addEventListener("submit", async event => {
  const commentForm = event.target.closest(".comment-form");
  if (commentForm) {
    event.preventDefault();
    const projectID = state.projectId;
    const taskID = Number(commentForm.dataset.taskId);
    const submit = commentForm.querySelector("button[type='submit']");
    submit.disabled = true;
    try {
      await request(`${projectPath(projectID, "tasks")}/${taskID}/comments`, {
        method: "POST",
        body: JSON.stringify({ body: commentForm.elements.body.value.trim() })
      });
      if (state.projectId !== projectID) return;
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
  const projectID = state.projectId;
  const dueAt = dateTimeFromInput(form.elements.due_at.value);
  try {
    await request(`${projectPath(projectID, "tasks")}/${Number(form.dataset.id)}`, {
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
    if (state.projectId !== projectID) return;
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

# Frontend integration brief: Modules 1–3

The API docs are served at `/api/docs/index.html` (Swagger). This document covers the behavior the UI must account for beyond the raw endpoint list.

## Contents

1. [Auth contract (Module 1)](#1-auth-contract-module-1)
2. [Tenant model (Modules 1–2)](#2-tenant-model-modules-12)
3. [Deletion is archival (Module 2)](#3-deletion-is-archival-module-2)
4. [Submission and review workflow (Module 3)](#4-submission-and-review-workflow-module-3)
5. [Screens most affected](#5-screens-most-affected)

---

## 1. Auth contract (Module 1)

**Every route except the public auth/invite ones needs `Authorization: Bearer <access_token>`.** That includes `/api/organizations`, `/api/users`, `/api/roles`, `/api/templates`, `/api/forms`, `/api/partners`, `/api/submissions`, `/api/assignments`, `/api/sections`.

Public only: signup, login, refresh, verify-email, forgot/reset password, partner invite accept, docs, `/`.

| Behavior | Frontend handling |
|---|---|
| Access token 15 min, refresh 7 days | Keep both; refresh on 401 |
| Refresh rotates | Each `/api/auth/refresh` returns a **new** refresh token. Store it and discard the old one; retrying with the old one fails |
| `POST /api/auth/logout` | Call it on sign-out to revoke the refresh token server-side |
| `is_active = false` or unverified email | Login/refresh can be rejected; show the message and force sign-out |
| Login/signup/forgot-password rate limit | `429` with `Retry-After` (seconds). Show a countdown, don't retry-loop |
| CORS | Your origin must be in `CORS_ALLOWED_ORIGINS` or the browser blocks everything |

**Role model** (one membership per user today):

- `owner`, `admin` → manage users, roles, org settings, templates, reviews
- `manager` → review submissions
- `member`, `viewer` → read-only for review/admin resources
- Partner users have no organization membership

UI gating should mirror that: hide role/user/org management from non-admins, and review controls from non-reviewers (the backend returns `403` anyway).

---

## 2. Tenant model (Modules 1–2)

- Users only see their own organization's data. Cross-tenant IDs return `403` or `404` depending on the resource.
- Roles are org-owned; platform roles (`organization_id: null`) are read-only.
- Templates are either platform library (read-only) or org-owned.
- Organizations endpoints always require auth: `GET /api/organizations` returns only the caller's orgs, `GET/PUT/DELETE /api/organizations/{id}` require membership/admin/owner respectively.

**Don't infer existence from errors.** Treat `404` as "gone or not visible" and `403` as "visible but not allowed".

---

## 3. Deletion is archival (Module 2)

`DELETE /api/partners/{id}`, `/api/forms/{id}`, `/api/templates/{id}` no longer destroy rows.

| After delete | What the frontend sees |
|---|---|
| List endpoints | Item disappears |
| `GET /{id}` / detail | `404` |
| Submissions of a deleted form/partner | **Still visible** through `/api/submissions` |
| Deleted partner | Assignments revoked, pending invites cancelled, vendor users deactivated + refresh tokens revoked |
| Deleted form | Live assignments revoked |
| Email reuse | A new vendor can use the deleted vendor's email — never treat email as a permanent identity |

There is no restore endpoint yet, so don't offer "undo". Remove the item from local state on a successful delete and navigate away from its detail page.

If a vendor is signed in while their partner is deleted, their next protected call fails; the app should sign them out on repeated `401/403`.

---

## 4. Submission and review workflow (Module 3)

### Submission payload additions

- `version` (int, starts at 1)
- `parent_submission_id` (omitted for version 1)
- `form_snapshot` on submission detail: the form definition at submit time

**Render historical answers from `form_snapshot`, not from the current form.** Fields can be renamed, reordered or deleted after the vendor submitted.

### Review state machine

```
pending → in_review → approved | rejected | revision_required
```

| Action | Request |
|---|---|
| Claim / start review | `PUT /api/submissions/{id}/review` `{"status":"in_review"}` |
| Decide | Same endpoint with `approved`, `rejected` or `revision_required` |
| Re-review | `POST /api/submissions/{id}/reopen`, then review again |

Direct `pending → approved` is rejected with `409 INVALID_STATE_TRANSITION`. The UI should show **Start review** while pending, decision buttons while `in_review`, and **Reopen** for terminal states (latest version only).

`revision_required` reopens the vendor assignment. The vendor resubmits, and the next submission has `version + 1` and `parent_submission_id` pointing at the previous one. Show the chain as history rather than replacing the old submission.

### Comments

- `POST /api/submissions/{id}/comments` `{ "field_key": "question_1", "body": "...", "is_internal": true }`
- `field_key` omitted → submission-level; present → per-answer
- `GET /api/submissions/{id}/comments`
- `DELETE /api/submissions/{id}/comments/{commentId}`

Only reviewers can create comments. Vendors see only `is_internal: false`; org staff see everything. Authors or org admins can delete.

### Statuses the UI must render

**Submission:** `pending`, `in_review`, `approved`, `rejected`, `revision_required`

**Assignment:** `assigned`, `submitted`, `revoked`, plus computed `overdue` when `assigned` and past `due_at`

### Key error codes

| Code | Meaning |
|---|---|
| `ALREADY_SUBMITTED` (409) | Assignment already submitted; disable submit while in flight and handle this gracefully |
| `ASSIGNMENT_REQUIRED` (403/409) | No live assignment |
| `INVALID_STATE_TRANSITION` (409) | Wrong review/reopen transition |
| `REVIEW_FORBIDDEN` (403) | Caller lacks reviewer role |
| `SUBMISSION_NOT_FOUND`, `COMMENT_NOT_FOUND` (404) | Gone or not visible |

---

## 5. Screens most affected

1. **Login / session handling** — refresh rotation, logout revocation, 429.
2. **Vendor detail** — delete now archives; assignments/invites/users are revoked; history remains in submissions.
3. **Form builder/detail** — delete archives; archived form detail is 404 but its submissions remain.
4. **Submission detail** — render from snapshot, show version/parent chain, review state machine, reopen, comments.
5. **Review queue** — status filters, role-gated actions, `in_review` claim step.
6. **Vendor work queue** (`/api/assignments/me`) — revision-required items reappear as assigned.

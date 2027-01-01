# Lighthouse: build script for the finished app

You are working on `faithbhasi/lighthouse`. This file is the whole job. It replaces every earlier instruction file for look, layout and flow. Where an open branch or an earlier plan disagrees with it, this file wins.

**Goal:** a simple, professional homelab dashboard with one-click patching that a non-technical person can use.

## 0. How to work

1. **First commit:** save this file as `docs/SPEC.md`, and add a short `CLAUDE.md` with the build and test commands and the line "Read docs/SPEC.md before changing any screen, and use the skills table in its section 0". Every thread then works from the same plan.
2. **Improve the app that exists. Do not start over.** Keep the Go backend, database, checks, update engine, sign-in, content security policy, form protection (CSRF) and tests. Change the screens and add what is listed here. Fix backend bugs you meet on the way, each with a test.
3. **Four pull requests:**

| PR | Contains | Sections |
|---|---|---|
| 1 | Saved details, credentials, security switches, database migration | 2, 7.3 |
| 2 | App shell, Systems | 1, 4, 5 |
| 3 | Overview | 3 |
| 4 | Automation, rest of Settings, audit log | 6, 7 |

4. Do not stop between PRs. Open one, then start the next on top of it. The owner merges.
5. One thread per PR. Never have two threads editing `style.css` or `layout.html` at once.
6. Each PR needs green CI, a click-through in a real browser at 1440 and 390 px, and its section ticked off line by line in the description. Say plainly what was not done or not tested. Add a few screenshots of finished screens only.
7. Finish or close anything already open before PR 1. Fold unfinished work into the PR above that covers it.
8. If something here is impossible or unsafe, say so in the PR and pick the closest safe option. Don't wait for an answer unless data could be lost.
9. After PR 4 and the two small PRs in the skills section, bug fixes only. New ideas go in `docs/LATER.md`.

### Skills: which one for which job

Load a skill at the moment in the "When" column. This file is the approved plan: it settles scope, layout and flow, so where a skill suggests a different design or plan, build what this file says. Where a skill would stop to ask the owner, choose the closest option in this file, note it in the PR, and carry on. Rule 8 still applies: wait for the owner if data could be lost.

| Job | Skill | When |
|---|---|---|
| New feature or bug fix, every PR | `superpowers:test-driven-development` | Before writing the code. Section 8 lists the tests |
| Something fails and the cause isn't clear | `superpowers:systematic-debugging` | Before the first attempted fix |
| Screens, PRs 2, 3 and 4 | `ui-ux-pro-max:ui-ux-pro-max` | Before each screen, for spacing, contrast, keyboard use, phone layout and charts. Colours and layout come from the mockup |
| Logins, codes, sessions, PRs 1 and 4 | `security-audit:security-audit` | Once the PR is ready, as a **diff review** of that PR only. Fix what it confirms, each with a test |
| Finishing, every PR | `superpowers:verification-before-completion` | Before saying the PR is done |

After PR 4, one small PR each, in this order:

1. **Polish:** `unslop:unslop` in its polish mode on the finished screens. Put its list of findings in the PR, and fix only spacing, wording, icons and alignment.
2. **Diagram:** `archify:archify`, one architecture diagram of how Lighthouse, its database, Proxmox, Docker and the update helper connect. Save it as `docs/architecture.html`. This repository is public, so use made-up machine names and addresses.

Ponytail may be running by itself. It keeps code short; everything listed in this file still gets built.

If a skill isn't available, do the job without it and say so in the PR.

---

## Pictures

`lighthouse-mockup.html` is a clickable sketch of the main screens. Use it for layout, spacing and flow. Its data is made up. Where it differs from this text, the text wins. Save it as `docs/mockup.html`.

---

## 1. App shell

1. Four tabs on the left: **Overview, Systems, Automation**, with **Settings** at the bottom. The menu can be collapsed. Tabs swap content without a full reload, and each keeps its own address so Back, refresh and bookmarks work.
2. **Nothing else is a separate page.**
   - **Drop-down:** for choosing something (Add, New, search, user menu, row menu, column header). Opens under the thing clicked, with no dark background.
   - **Popup:** for a form, steps, or something running (add, edit, update, log). Its content changes inside the same popup, and its buttons stay in view. On a phone it comes from the bottom edge, as wide as the screen.
   - Esc or a click outside closes either one. Ask first if typed details would be lost.
3. **Search ("jump to")** is a drop-down under the search box, not a box in the middle of the screen.
4. User menu top right: signed-in name, theme, Sign out.
5. **Use sub-tabs instead of long scrolling pages.** At 1440 x 900, no Settings screen scrolls. Phones may scroll.
6. One button style per purpose, one spacing scale, labels lined up with their fields, fields no wider than they need to be.
7. Without JavaScript the same links still open working pages.

---

## 2. Saved details: type it once, never again

**Rule: never ask for something Lighthouse already knows.** Every form opens filled in, and every filled-in value can be changed.

### 2.1 What is saved for each system and container

| Detail | Source | Today |
|---|---|---|
| Name | Docker, Proxmox or typed | Saved |
| Group | Name of the Docker host, or typed | Typed only |
| Address | The one used when it was added | Saved, but not reused by the update popup |
| Port and link | The container's published port | Not read |
| Host | Docker or Proxmox | Saved |
| SSH username | Last one that worked | Saved after the first update |
| SSH host key | Approved once | Saved after the first update |
| SSH password or key | Only if the owner saves it, encrypted | Works, with limits |

### 2.2 When a Docker host is added
1. Save every container's name, group, state, image and published ports. The ports are in the Docker reply already being read.
2. Work out each link:
   - Published port: **the Docker host's IP + that port**. Don't use the container's internal IP; a browser can't reach it.
   - Own address on the home network (macvlan/ipvlan): that IP.
   - Host networking or no published port: leave empty and show "Add address".
   - Several ports: use the one that answers as a web page and offer the others in Edit.
3. Create an app tile for each container with a web page. Databases and helpers appear in Systems but get no tile unless the owner adds one. A container with its own address on the home network that Lighthouse cannot reach (macvlan) gets a tile for its port 80, and the dot of that tile follows the container.
4. Before saving, show "Found 10 containers. 6 have a web page." with tick boxes.
5. Hosts, NAS and Home Assistant get a tile from their own address.

### 2.3 Keeping it right
1. Each check refreshes details that came from Docker or Proxmox. **Never overwrite a value the owner edited**; offer "Use detected value".
2. Match recreated containers by name and Compose project, not container ID.
3. A missing container shows "Not found" with Remove. A tile the owner removed stays removed.

### 2.4 Credentials: two kinds, kept apart

| | Check credential | Update login |
|---|---|---|
| Used for | Checking for updates and usage | Installing updates and running scripts |
| Rights | Read-only | Administrator |
| Given | When the system is added | When first needed |
| Saved | Always, encrypted | **Not saved by default.** Saved only if the owner chooses |

1. The check credential is never used to install anything, and the update login is never used for checks. Exception, decided by the owner on 2026-12-24: Home Assistant may use one token for both. Exception, decided by the owner on 2026-12-29: after a check of a Docker host, its saved update login may be used to read whether the machine needs a restart and, since 2026-12-30, which system updates wait, when the last ones were installed and how long the machine is up, and nothing else.
2. Every row in Systems and in Automation > Updates has a **Credentials** button. Both open the same popup: Save, Change, Test, Forget.
3. A container updates through its host, so its popup says "Uses the login of Docker-VM" and links there. Don't ask for one login per container.
4. No saved value is ever shown again or sent to the browser. Show only "Saved login: name, changed 3 days ago".
5. The update popup opens with name, address and username filled in **the first time too**. Typing a different login once does not replace the saved one unless "Save this login" is ticked.
6. **If the address or host key of a system changes, forget its saved login and ask for it again.** Otherwise someone at an open browser could point a saved password at another machine.
7. A saved login may update an operating system only through the existing helper script. Keep that rule, and make installing the helper one step inside the popup: "Set up saved updates for this machine".

### 2.5 Storage
Same SQLite database. Add an `items` table (containers, VMs, LXCs) and an `apps` table, each keeping "detected" and "edited" values. Migrate existing apps, bookmarks, logos and logins without loss, and take a copy of the database first.

---

## 3. Overview

Top to bottom:

1. **Check for updates**, top right, always visible. Plain animation while checking, then "Last checked 5 min ago". The page refreshes itself when a check or update finishes.
2. **Health:** systems watched, **counting every container, VM and LXC** ("14 watched: 4 hosts, 10 containers"); updates waiting; checks failing; next scheduled job; one ring chart (up to date / updates waiting / problem).
3. **Notifications:** fixed height, scrolls inside, never pushes other boxes out of line.
4. **Apps and bookmarks:** one section. Logo on top, name below, click opens in a new tab, drag to rearrange. Hover, keyboard focus or long press shows status, CPU, RAM, last checked, last patched and host.
5. **Update history**: a bar for each of the last 14 days (updated, failed, and what waits now), and below it what was updated and when, and what failed with the reason.
6. **Systems table** (section 4), always at the bottom. Sorting only, no filters.

Customise opens edit mode at once (owner, 2026-12-29). There you drag and resize widgets on small squares, add widgets, open **Apps and bookmarks**, and change each widget with its settings button. "Which systems show" is removed. "Look and CSS" moves to Settings > Appearance. "Export layout" moves to Settings > Backup.

Logos: one box that accepts paste, drag and drop, or a click to choose. It takes PNG, JPEG, GIF, WebP and SVG; the browser turns each into a small PNG, so the server never stores an SVG. Every system, container, VM and LXC has one in its details. An app or bookmark shows the logo of the system it is linked to until it has its own. Fallback is the first and last letter of the name.

---

## 4. Systems table (Overview and Systems)

| Column | Shows |
|---|---|
| Name | Logo and name |
| Status | Green = running, orange = running with an update or restart waiting, grey = off, red = failed or unreachable. Always with a word |
| Host | Docker host or Proxmox node |
| CPU, RAM | Percent; RAM also shows the amount used |
| Updates | "2 available" or "Up to date" |
| Last checked | When updates were last checked |
| **Last patched** | Date last updated |

- **Last patched** counts only updates run from Lighthouse today. Also detect a version or image change between checks, and read the package manager's history where possible. Hover shows the source. Show "Unknown", not "-".
- Usage refreshes on its own timer (off, 1, 3, 5 or 15 minutes), separate from update checks.
- Row menu: Update, Credentials, Restart, Start, Stop, Edit, Details, Remove (with confirmation).

---

## 5. Systems tab

Two sub-tabs: **Systems** and **Credentials**.

**Systems**
1. A tree that collapses: Proxmox > VM or LXC > Docker > containers. Suggest which VM a Docker host runs on by matching IP address; the owner confirms.
2. Remove the search box, the filter and sort boxes, Compact, Apply, Saved views and the "Details of" rows.
3. Sort and filter from the column headings: click to sort, a small arrow opens that column's choices. A filtered column is highlighted, with Clear. Remember the last sort.
4. **Add**, top right: a two-level drop-down, then one popup. Build on the Add drop-down from PR #86.

| First | Second |
|---|---|
| Host | Proxmox VE, TrueNAS, Home Assistant, Linux |
| VM | Home Assistant, Linux |
| LXC | Linux |
| Containers | Docker |

5. The popup asks for name, group, address and the certificate or token that type needs, tests the connection, then shows what it found (2.2).

**Credentials**
One table of every system: check credential, update login, last changed, Test, Change, Forget. Registry logins (GHCR, Docker Hub) go below. This replaces Settings > Logins & credentials.

---

## 6. Automation

Tabs in this order: **Updates, Armed & schedules, Jobs, Scripts**.

1. **Remove everywhere here:** Saved views, search boxes, the red warning boxes used for normal steps, and the "Credentials: memory only" button.
2. **Updates:** every system and container, always all of them. One filter: All, Pending, Failed. Each row: name, what is waiting, last patched, **Credentials**, **Update**.
3. **Armed & schedules** and **Jobs** keep their present layout, minus the items in point 1. A job's log opens in a popup.
4. **Scripts:** the list of saved scripts, with Run and Edit. "New script" here only writes and saves the script.
5. **New** is a drop-down: **Update, Restart / start / stop, Run a script**. Each opens **one popup** whose steps change inside it:

| Step | What it shows |
|---|---|
| Where | List of systems with logos. Only ones that can do this action |
| When | **Month calendar** plus digital clock. Now, Once, Daily, Weekly or Monthly |
| Login | Only if no saved login fits. Fill in the username. Offer "Save this login" |
| Review | One plain sentence, with the exact commands under "Show commands" |
| Confirm | Asks for password and code only if the switch in 7.3 is on |

   - For Weekly, clicking a date picks that weekday. For Monthly, days 29 to 31 run on the last day of shorter months. Show the next three run dates.
   - Back never loses what was typed.
   - A repeating update needs a saved login. Offer to save it in the Login step instead of showing an error.
   - Script is chosen in the Where step, with "New script" beside it.
6. After Update or Run, the live log appears in the same popup. Closing it does not stop the job.

---

## 7. Settings

Tabs in this order: **General, Alerts, Security, Audit, Appearance, Backup**. Use sub-tabs where a tab would scroll.

### 7.1 General
Sub-tabs: **Checks and clock**, **Limits**, **Address** (external URL, Home Assistant summary token), **About**.

### 7.2 Alerts
Everything about alerts, including the alert mode and weekly day that are in General today.

### 7.3 Security (new)

**Sub-tab 1: Codes and session.** One on/off switch per action.

| Ask for password and authenticator code when... | Default |
|---|---|
| Signing in | **On** |
| Updating now | Off |
| Arming an update | Off |
| Creating or changing a schedule | Off |
| Running a script | Off |
| Saving a login | Off |
| Restarting, stopping or shutting down | **On** |

Rules:
1. The server enforces every switch, not only the screen. Use one function for all actions.
2. **Making anything less strict always asks for password and code**, and is written to the audit log. So does changing the password or authenticator, making backup codes, downloading a backup or restoring one. These have no switch.
3. **Every switch can be turned off, the sign-in code included.** Turning that one off shows a plain warning ("Anyone who learns your password can sign in and run updates") and an "I accept the risk" tick box. Offer to turn the other switches on, but don't force it. While it is off, show a small "Sign-in code is off" note in this tab.
4. Remove the present rule that turns on the code for Update now whenever a login is saved. The switch decides.
5. A schedule that restarts or shuts something down follows the restart switch as well as the schedule switch.
6. On upgrade, apply these defaults and show one notice linking to this tab.
7. With all switches off, form protection, rate limits and the audit log still apply to every action.
8. Single sign-on users confirm with their identity provider wherever a code would be asked.

**Session**, on the same sub-tab. Moved here from General > Limits and sessions.
- **Shortest password:** 1 to 64 characters, default 1 (any length). It counts for new passwords. Making it shorter asks for password and code.
- **Sign out when idle:** 15 min, 30 min, 1 hour, 4 hours or Never. Default **30 minutes**. This is new. Only real use counts as activity; the page refreshing itself does not. Warn one minute before, with "Stay signed in". Running jobs carry on.
- **Longest session:** how long one sign-in lasts, 1 to 168 hours. Exists today, default 12.

**Sub-tab 2: Sign-in activity.** Successful and failed sign-ins and lockouts: time, user, IP address, browser, result. Failed ones stand out. Below it, signed-in devices with "Sign out" and "Sign out all others". Browser and device are not recorded today, so add them.

**Sub-tab 3: Account.** Change password, set up a new authenticator, backup codes, phone approval. Each opens a popup.

### 7.4 Audit

**Grouped by day. Days are collapsed, and each shows a one-line summary.**

```
Last 7 days                                        (open)
  > Today        6 checks, 2 updates, 1 sign-in
  > Yesterday    4 checks, 1 failed
  > Monday 21 December ...
> Last week        (opens to its days, each day opens to its entries)
> 2 weeks ago
> 3 weeks ago
> Last month
> 2 months ago
```

1. Only "Last 7 days" is open at first. Opening a week or month lists its days; opening a day lists its entries. Load entries only when opened.
2. No date appears in two groups. Use the time zone set in Lighthouse.
3. Filter: All, Checks, Updates, Sign-ins, Changes, Failed.
4. **Checks for updates.** Today a finished check writes one line named `scan` with totals only. Record for each check: who or what started it (person or schedule), how long it took, and for each system the result, updates found, and the reason if it failed. Also record a check that was skipped or did not finish.
5. Fold repeated scheduled checks with nothing new into one line: "Checked 24 times, nothing new".
6. Plain words instead of code names: "Checked for updates", not `scan`.
7. The page shows only the newest 300 entries today, although a year is kept. Make the whole year reachable.
8. Never write a password, token or code to the log.

### 7.5 Appearance
Changes show at once in a small preview. Save, Cancel, and "Reset to default". Sub-tabs:

| Sub-tab | Options |
|---|---|
| Theme | Light, Dark (bluish black), Dev; match my device; 4 to 6 ready-made looks |
| Colours | Accent from a palette or any colour, separate for light and dark; warn if text becomes hard to read |
| Layout and text | Density, text size, font (3 or 4 built in), corners, card style (flat, outlined, raised), tile size, menu style |
| Background | None, soft gradient, or own picture with blur, dimming and card transparency |
| Name and logo | App name, logo, browser icon |
| Advanced | Grid columns, custom CSS |

Much of this already exists on the separate "Look and CSS" page. Move it here and remove that page. Fonts and pictures are served by Lighthouse, never from another site.

### 7.6 Backup (last tab)
Download backup, restore, layout export and import.

---

## 8. Tests that must exist

**Saved details**
- Adding a Docker host with 10 containers saves all 10 with name, group and host. Only those with a web page get a tile.
- Links are right for a published port, macvlan, host networking and no port.
- Edited values survive a new check and a recreated container. Removed tiles stay removed.
- The update popup is filled in the first time. A one-off login leaves the saved one unchanged.
- Changing an address or host key forgets the saved login.
- An existing database upgrades with every app, bookmark, logo and login intact.

**Security**
- Every switch, on and off, tested against the server directly, not through the screen.
- Loosening a switch without a valid code is refused. Turning off the sign-in code needs a valid code and the ticked box.
- An idle session ends on time even with the page left open and refreshing itself. A running job is not affected.
- No password, token or code appears in any page, reply, job log or audit entry.

**Screens**
- Opening anything other than the four tabs and their sub-tabs never changes the page address.
- Long notifications don't move other boxes. "Systems watched" counts containers.
- A calendar schedule runs on the right date for Once, Daily, Weekly and Monthly, including the 31st and clock changes.
- Audit groups are right on a Monday, on the 1st of a month and on 1 January, with no date in two groups.
- A scheduled check, a manual check and a failed check each appear in the audit log with each system's result.

**Missing today:** tests for Proxmox and Docker start/stop/restart, running a script, and snapshots, using fake servers. Run the browser scripts in `e2e/browser` in CI.

**Final report:** list what was built, what differs from this file and why, and what could not be tested without real machines.

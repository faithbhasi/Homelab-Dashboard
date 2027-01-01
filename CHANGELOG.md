# Changelog

Short summary of what changed. Numbers are pull requests. Newest first.

## 2027-01-01

- **AdGuard and others with their own address get a tile** Docker keeps such a container apart from its own host, so Lighthouse never saw its web page. It now gets a tile, and the dot shows whether the container runs.
- **Tiles are called after the app** `immich_server` of the project `immich` is called immich on the Overview. A name you typed stays.
- **Update history** It replaces the coloured squares of Check history on the Overview. A graph shows for each of the last 14 days how many updates there were, how many went through and how many failed, and what waits now. An update that failed and then went through the same day counts as updated. Below it is what was updated and when, and why something failed. Updates you did by hand are in it too.
- **Top bar** The title is no longer cut off, and the button says "Check for updates" again, on a phone that shows the desktop site. Long lists in Health are not cut off there either.
- **Lighthouse updates itself** Update now works on Lighthouse too, once you allow it in the popup. It is off at first. Lighthouse is away for about a minute, and the page comes back by itself. See [updates.md](docs/updates.md).

## 2026-12-31

- **Fixed** When a machine refuses the password of an update, the popup says in short whether it was the one you typed or the saved one. It used to say "You typed" for both.
- **Built from Git** A container that is built on its own machine can be updated: Update now gets the newest code with `git pull`, builds it again and restarts it. After that, a check tells you when GitHub has newer code. See [updates.md](docs/updates.md).
- **Fixed** When an update could not start, the popup said only "The server could not do that (502)". It now says why, for example that the login was refused.
- **Overview** The table of all systems has Start and Stop, on a phone and on a computer, where they are allowed. A host that did not answer its last check is not asked, so it cannot slow the page down.
- **Phone** Popups come from the bottom edge at full width, with their buttons always in view, and no longer open the keyboard by themselves. The top bar shows its title again. Lists fit in two lines, with the buttons on the right.
- **Alignment** Buttons and fields beside each other have one height, and small labels sit on the line of the text beside them. A browser check now measures this on every page.
- **Details popup** A logo is saved as soon as you add it, and the × on its corner removes it. The box is only as big as the logo. Next to it are Start or Stop (Stop for a machine), and Update now when something waits or Check for updates when nothing does.
- **Fixed** A Docker host no longer counts the updates of its containers as its own. Its "2 available" opened a system update with nothing to install. The Update button under Notifications now opens the containers it names.
- **Fixed** When the saved login may not update a machine yet, the update dialog opens the password field and says why, instead of refusing after you press Update now.
- **Security** An alert that could not be sent no longer writes the web address of its channel, which can hold a token, to the log.
- **Status** says **Online** instead of Running, which read as if an update was running.
- **Password** There is no minimum length any more. Set one in Settings > Security. Making it shorter asks for your password and a code.
- **Image** Every merge to `main` publishes `ghcr.io/faithbhasi/lighthouse:latest`, so you can update with `docker compose pull && docker compose up -d` instead of building it yourself.
- **Name** The repository is called `lighthouse` now. Old links still work. An existing install keeps working; to use the new address: `git remote set-url origin https://github.com/faithbhasi/lighthouse.git`.
- **Docker socket proxy** It can be updated from Lighthouse like any other container, after the others. It joins automatic updates only when you tick it by name. Its shared network must be in its compose file, see [updates.md](docs/updates.md).
- **Fixed** On Automation > Updates, a Docker host no longer repeats the updates of its containers. Its row counts, and its Update button installs, only the updates of the machine itself.

## 2026-12-30

- **Uptime** A Docker host with a saved update login shows how long the machine itself is up.
- **Logos** Every system, container, VM and LXC can have a logo: click its name and use the Logo box. It shows in the systems table on both pages, and apps and bookmarks linked to it use it until they have their own.
- **Logos** can be SVG files too. Your browser turns them into a PNG before they are sent.
- **Last patched** shows the updates of a machine that Lighthouse installed. They were recorded but never shown. For a Docker host with a saved login it also shows updates you installed by hand, and a container starts with the day it was created. Hover over the date to see how it is known.
- **Docker hosts** show the system updates that wait on the machine itself, Docker included, when an update login is saved. They count, alert and join Update all like the others. If its SSH key is restricted, copy `lighthouse-ssh-gate` to the machine again.
- **Security** Wrong passwords and codes sent at the same moment are counted one by one, so the limit on guesses holds.
- **Security** The Proxmox token of a scheduled power action is forgotten when the address or certificate of its server changes, as saved logins were already. Arm the schedule again after such a change.
- **Fixed** A machine that takes the connection and then goes silent no longer stops all later checks. Its own check fails after three minutes at most.
- **Fixed** Single sign-on accounts can confirm a protected action in Chrome and Edge.
- **Security** Someone who types your user name again and again can no longer lock you out of a browser you signed in with before. Unknown browsers are still locked out.
- **Security** One confirmation with single sign-on approves one action, also when several are sent at the same moment.
- **Security** A container whose compose folder comes from its image, not from Docker Compose, is no longer updated by Lighthouse. A harmful image could have run commands on the machine that way. The Docker socket proxy needs `IMAGES=1`, as it did for finding updates.
- **Security** Backups are signed. Restoring one that was changed, or that an older Lighthouse made, warns first and asks you to tick a box.
- **Security** Restoring a backup keeps the password, authenticator and backup codes you use now. Replaced ones, and a replaced summary token, no longer come back.
- **Security** A machine or registry that sends endless data can no longer fill the memory.
- **Security** Layout, display and all other actions share one limit of 120 a minute.
- **Fixed** The snapshot token of a Proxmox server can be erased on the server's own update settings, also when no guest is linked to it any more.
- **Fixed** With JavaScript off, a page that reloads itself signs you out when you are idle.
- **Update order** Containers first, databases last among them, then the machines under them, then Proxmox. The machine Lighthouse itself runs on goes last.
- **Update all** shows the live progress of every update, one after another. Those that have not started say "waiting" and can be cancelled one by one.
- **Fixed** A second press of Update now, or closing the dialog in another tab, no longer cancels the updates that wait. When a schedule comes in between, they wait for it.
- **Fixed** A job or schedule that you cancel stays cancelled, also while another one is running.
- **Fixed** When Lighthouse restarts during a system update, it signs in with the saved login afterwards and reads the machine's log for the result. Without a saved login the update is shown as failed with "its result is not known", not as done.
- **Fixed** A restart no longer drops a scheduled update that is due at that moment, ends a schedule for good, or leaves a job running for ever.
- **Fixed** A machine that goes silent during its update is given up after a minute, so the other jobs carry on.
- **Fixed** An update armed for later can be cancelled under Automation without a login.
- **Containers** start in a group named after their Docker host, not after their Compose project. A group you typed stays.
- **Next check** shows the real time of each system, also when it has its own interval.
- **Fixed** A mistyped address is shown as an error. It could stop Lighthouse.
- **Fixed** A browser tab that was left open can no longer change or remove a newer app, widget, system, script or alert channel.
- **Scripts** Editing one says which schedules will run the new commands.
- **Fixed** A restart that fails is recorded as failed. For a VM or LXC, Lighthouse asks Proxmox for up to eight seconds how it went.
- **Fixed** A machine that is off says that it does not answer, not that the container or VM was not found.
- **Fixed** Restart and Stop are no longer offered for Home Assistant and TrueNAS systems, where they cannot work.
- **Fixed** Long names no longer push buttons off the screen.
- **Fixed** "Allow Lighthouse to update it" in the update dialog works with one press. It showed an error.
- **Alerts** An update that a restart of Lighthouse interrupted is told as failed. The scheduled update of a machine counts as an automatic one, and your own update that is skipped as yours.

## 2026-12-29

- **Proxmox steps** say that the user needs the PVEAuditor role on `/` too, not only its token.
- **Customise** opens edit mode at once. Widgets sit on a grid of small squares: drag them anywhere, pull any edge or corner, very small or very big, and see the result while you drag. Add widgets and apps from the same bar. S, M, L and Full width, the Widgets page and the number of columns are gone. Your board keeps its look until you save a new one.
- **Several Apps widgets** Add Apps and bookmarks again and choose which groups each one shows. Tiles can be dragged from one to the other.
- **Order and filter** Containers, VMs and LXCs, Resources and Apps can be sorted in their settings; the first two can show only what runs, or only what does not.
- **Setup guide** "Finish setting up Lighthouse" is one of the notifications now, not a bar above the Overview.
- **Add and New** are in the row of tabs, next to the last one, not at the far end of the top bar.
- **Alignment** More room between Uptime and Updates, one inset for the tables of Automation, numbers on the right in the Containers and VMs widgets, whose text is no longer red, and tick boxes in line with their text.
- **Uptime** The systems table has a column with how long each system and container is up. Click it to sort.
- **Restart needed** A Docker host with a saved update login shows it when the machine waits for a restart, as Debian and Ubuntu systems did already. Under the status of every system it says "No restart needed" or "Restart not known", and its details say whether a restart is needed, or why that is not known.
- **Fixed** Changing the theme keeps you on the page you are on. Moving, adding or removing a widget or app under Customise keeps the popup open. Changing the theme while editing the layout no longer drops moves that were not saved.
- **Start and Stop** The buttons on the Systems page have a colour and a symbol: green to start, red to stop.
- **Audit log** You choose how long it is kept, in hours, days or years, under Settings, Audit. The default is still a year. A shorter time asks for password and code.
- **Checks in the log** A system's recent activity shows its last check, and scheduled checks that found nothing new list the time of each.

## 2026-12-27

- **Off is grey, not red** An app, VM or LXC that is switched off has a grey dot, is counted as off and not as a problem, and has no updates: none are shown, alerted or installed by themselves until it runs again. Red is for what failed or cannot be reached.
- **Fixed** Containers without a memory limit showed no RAM, and the RAM of their Docker host was a share of the wrong total (more than 100%).
- **Disk** A new column shows the disk use of each container, VM, LXC and host, next to CPU and RAM. For a container that is its image and what it wrote itself, not its volumes and mounted folders. The total of the disk is known for the Docker host Lighthouse runs on.
- **Totals** The row of a host shows its use and the whole: 4.9 GB (51%) of 9.7 GB.

## 2026-12-24

- **Apps and bookmarks** Small groups share a row instead of taking one each, and a long section no longer runs over the one below it.
- **Adding and editing systems** The forms of Proxmox, Linux and Docker ask for the **SSH user** for updates, and the whole update login (for Home Assistant its update token) follows on the same page after saving. An address typed without `http://` and port gets the usual ones, and a failed test says when the port is missing and what the address was before.
- **Start and Stop buttons** Every container, VM and LXC row under Systems shows the one that fits. With a read-only Docker proxy Lighthouse now does it **over SSH** at the machine's own address, see [docs/docker-control.md](docs/docker-control.md).
- **Home Assistant** One token can now do both: **Use the check token** under Credentials takes over the one saved for checks, and pasting it is no longer refused.
- **Alerts** A box for each event under Settings, Alerts: sign-ins, checks, apps that stop, start or fail, systems that stop answering, and updates that are scheduled, start, succeed or fail. New ones are off until ticked. Phone setup through Home Assistant: [docs/alerts.md](docs/alerts.md).

## 2026-12-23

- **Automatic updates** A system can install each update **as soon as a check finds it**, next to weekly and once. Off by default, under Update settings. One box allows every container on a Docker host except databases and DNS servers. A failed update sends an alert and is not tried again by itself.
- **Home Assistant updates** Update now, schedules and automatic updates work for Home Assistant, through its own API and a second token instead of SSH.
- **Edit in the details popup** Name, address, port and logins of a system can be changed where you see them.
- **User names are remembered** for each system as you type them. Passwords are kept only when you tick *Save this login*.
- **Fixed** A maintenance window set to run once could not update operating system packages.
- **Sign-in page** The form is in the middle again on wide screens, as are first setup, the authenticator page and the code page.
- **Security fixes** The optional SSH key filter (`lighthouse-ssh-gate`) let a second command through after a line break: **if you installed it, copy it again** from the system's update settings, which now show it. With single sign-on, a confirmation now needs a provider that says when you signed in (`auth_time`). The database file is private to Lighthouse's own user. Checks and alert channels follow the same rate limit as every other action.
- **Polish** Labels in sentence case, small text on the same line as the name beside it, even gaps above buttons, line icons for the theme button and widget settings, and widgets listed by their real names. Tooltips no longer flash when a page loads.
- **TrueNAS** The update dialog no longer offers `apt-get` for it, which could not work: it says to install the update from its own page.
- **Automation** Four tabs: **Updates**, **Armed & schedules**, **Jobs** and **Scripts**. Saved views and the search boxes are gone. **New** updates systems, runs a script or restarts, stops or shuts down containers, VMs and LXCs, now or once, daily, weekly or monthly.
- **Settings** General, Alerts, Security, Audit, Appearance and Backup, with sub-tabs, and nothing scrolls on a 1440 x 900 screen. **Audit** reads as sentences grouped by day, week and month, and every check lists what each system gave. **Appearance** has a live preview, five ready-made looks, an accent for Light and one for Dark with a warning when it is hard to read, three fonts, card style, tile size, and a background gradient or picture with blur and dimming. **Backup** can restore a downloaded file. The separate Look and CSS page is gone.

- **Overview** One **Check for updates** button in the top bar with the time of the last check; the page updates itself when a check or an update finishes. **Health** is one ring over every host, VM, LXC and container. **Notifications** keep their height and scroll inside. Apps and bookmarks are one section (existing bookmarks were moved into it), opened in a new tab, rearranged by dragging, with details on hover, focus or a long press. The systems table is always last. **Customise** has three items; the look moved to Settings > Appearance and layout export to Settings > Backup. Removed: Arrange tiles, the separate Bookmarks page and hiding a system from the Overview. The previous layout is kept as the preset "Before the update". How often one system is checked is now on its own form.

## 2026-12-22

- **Popup sweep 2** **Add system** is now a drop-down listing the types directly (Proxmox VE, TrueNAS, Home Assistant, Linux host, VM, LXC, Container). Picking one opens a single popup with that type's form, with Fetch certificate, Save and test connection and any error inside it, instead of three pages in a row. Removing a system asks inside the same popup, and the details popup closes when you press Edit so only one is open. A job's log and Rotate credential open in a popup too (click-tested). Without JavaScript the drop-down items are plain links to the pages.

- **Popup sweep** Pages that were only a form or a short task now open in a popup over the page you are on, with every step inside: **New automation** (What, Where, When, Review, Confirm), Add and edit a system, **Apps**, **Bookmarks**, **Widgets** and the Look and CSS settings from Customise. A finished action closes the popup and shows its result on the page; a refusal or the next step stays in the popup; Esc, Cancel and the × close it. The big empty gap above "What do you want to automate?" is gone. Without JavaScript, or with Ctrl/middle click, the same links open their pages as before. The main sections (Overview, Systems, Automation, Settings) and confirmation pages for removing a system stay pages.

- **T1** The Overview ends with a read-only **Systems list**: Name, Type, Where, Status, CPU (with a small graph of the last day), RAM, Disk, Updates, **Last updated** (when the last update went through), Last checked and **Uptime**. Columns drop out by width (Disk and Last checked on narrower screens), and Columns still chooses. Every Overview gets the list once, at the bottom; remove it from Customise if you do not want it. The **Systems** page has the same columns, and a click on a container, VM, LXC or host opens its details in a popup over the page (without JavaScript the row unfolds as before). The row menu on Systems offers Restart… and Stop… for a container and Reboot…, Shut down… and Force stop… for a VM or LXC, each opening a popup that asks for your password and a fresh authenticator code (a refusal is shown in the popup); Start asks for nothing. **Settings → Limits** has **Refresh usage every** Off, 1, 3, 5 or 15 minutes and **Keep usage history for** 24 hours (default) or 7 days, with a hard cap on stored rows. Every poll stores CPU and memory of nodes, VMs, LXCs and containers, which feeds the graphs. The new **Resources** widget (Customise → Widgets) lists the running containers, VMs and LXCs using the most CPU and RAM as bars.

- **Widget alignment** Outside edit mode, widgets in one row share one height and every row reaches both edges of the board, with no gap left by a removed or merged widget (boards saved before the Notifications merge are tidied the same way; Customise still shows and saves the exact places). Notifications no longer scrolls inside itself and its buttons drop under the text when the widget is narrow. Results stored by an older version read like new ones: registry errors in plain words, and Lighthouse's own unpublished image as built locally, so Checks failing no longer counts it.

- **L1** Apps are tiles with the logo on top and the name below. In **Customise** you can rearrange them: drag with the mouse, hold and drag with a finger, or press Space on a tile, move it with the arrow keys and press Space again; tiles move between groups and the order is saved on the server at once. Every app has one **Logo** control in its row: a thumbnail you click opens a single zone where you drop a picture, paste one (Ctrl+V) or choose a file. Big pictures are shrunk in the browser to 256 px; the server checks type and size and says why when it refuses. Without a picture the tile shows letters (the first and last letter of a one-word name, the first letters of the first and last word otherwise); "Pick an icon" offers the built-in set and emoji, and **Use letters, remove the picture** clears it. The same logo tile now shows in the Apps widget, bookmarks, the Systems list, the Update dialog and its rows. The separate Logos section and upload form are gone; the same picture is stored once. Not done yet: SVG upload, a per-widget S/M/L size (the group size stays), logos in the Automation target picker.

- **Compact layout** No page needs sideways scrolling any more, from a phone to a wide screen. The Overview is content-sized outside edit mode: empty Apps, Bookmarks and Check history take one line and tall widgets show everything, so the page is about half as long (edit mode keeps the fixed grid). The Systems list keeps the name readable and drops its least useful columns as the space shrinks (Columns still chooses), the Pending updates table in Scripts & patching has five columns instead of seven (next run and last result moved under the name) and becomes stacked rows on narrow screens, tab bars wrap instead of scrolling, and the filter bar is smaller. `e2e/browser/layout.js` fails if any page scrolls sideways at 1440, 1100, 820 or 390 px.

- **Q1** Customise is a small drop-down right under its button (a bottom sheet on phones): no backdrop, title or close button, arrow keys move through it, Esc or a click outside closes it and the focus goes back to the button. Automation opens on **Scripts & patching**, then **Armed & schedules**, then **Jobs** (old `?view=` links still work). The Automation badge counts only scheduled items that failed or are not armed, never updates that are merely waiting. The New flow offers Every day or On chosen days, and fills in the Proxmox node when the command preview would have shown `/nodes//qemu/…`. Removing a system now asks first and names it. Turning on **Allow power actions** asks for your password and a fresh code. "Systems watched" reads "5 · 3 up to date · 2 need updates".

- **D1** The update dialog opens in place from every Update button (Overview, Systems, Automation → Scripts & patching, app tiles, row menus): no page change, no history entry. The dialog says "Updating N of M selected", lists every system left out with the reason and an Open link (so the Overview count and the dialog agree), and an empty bulk **Update now** is disabled with "Tick at least one system", and a forced empty post is answered inside the dialog instead of a silent redirect. Each machine's login is one collapsible card (collapsed when a login is stored), required fields show an inline message instead of the browser bubble, the body scrolls under an opaque header, finished logs fold away, **Open as a page** moved to the footer, and the Reboot needed button now appears. Without JavaScript the same pages work as before.

## 2026-12-21

- **P10** No update modes in the UI: Notify only, Manual, Armed and Scheduled are gone from the screens. What Lighthouse may do per system is the Notify only switch plus what you arm or schedule (each asks for your password and a code). Containers have two switches, **Allow Lighthouse to update this container** and **Also by itself in the maintenance window** (the second needs a password and a code). A container with updates switched off is left out of Update now before anything starts, with an **Allow Lighthouse to update it** button right there (the old "update it anyway, just this once" link is gone, because the job started and then failed its checks). No message says "policy" any more. Docs rewritten to match. The stored mode and policy values are unchanged, so upgrading needs no migration.

- **Paste an icon from a website**: the Apps page has a visible paste box. Right-click an image on any site, choose *Copy image*, press Ctrl+V anywhere on the page (or in the box, or in a Logo field) and it is uploaded and chosen. JPEG works as well as PNG, copied HTML or a link on the clipboard no longer gets in the way, you can drop a file on the box, and a clipboard with only a link says to use *Copy image*.

## 2026-12-20

### v3 rework
- **P0** quick fixes: midnight-proof backup test, no repeated one-of-a-kind widgets, slim search box (#56); e2e and stale-scan fixes (#58, #59).
- **Check for updates without a reload**: Overview, Systems and Automation no longer reload themselves. "Check now" shows a "Checking for updates…" animation, then the page swaps in the new time, badges and widgets in place (`livepage.js`, `/live/events`). The meta refresh remains only inside `<noscript>`.
- **P6** clock picker: one calendar and clock component (`clockpick.js`) for the Arm popup, schedules, maintenance windows and the nightly check time, with a 12/24-hour setting and the time zone shown. Times in the past and times the clocks skip (summer time) are refused with a clear message.
- **P11** Logos for app tiles: upload an image (PNG, JPEG, GIF or WebP, up to 512 KB) or **paste one from the clipboard** (click a Logo field on the Apps page and press Ctrl+V), or pick one of 16 built-in icons. With none chosen the tile shows the first letter, as before. Images are stored in the database (so backups carry them), checked by content (SVG is refused), served only to a signed-in session with `nosniff` and a sandbox policy.
- **P2 + P9** Systems: one table (Name, Type, Where, Status, CPU, RAM, Updates, Last checked, Last reboot) used by the Systems page and the Overview "Systems list" widget, with a row menu (open, update, update settings, reboot, shut down, check now). The Systems page groups by **Hosts, VMs, LXCs, Containers**; "Group by" can also be Host or Nothing.
- **P8** Settings: tabs are General, Alerts, **Logins & credentials**, Audit, Backup, Appearance. General is four cards that each save on their own (refresh and clock, alerts, limits and sessions, external URL); stored logins, registry logins, the Update now password rule, the second check and change password moved to Logins & credentials. A "Saved." toast replaces the banner (it stays a banner without JavaScript). Appearance shows the three themes as preview cards.
- **P4 + P5** Automation: tabs are now **Armed & schedules**, **Scripts & patching** and **Jobs**, with one **+ New** flow (What, Where, When, Review with the commands, Confirm with password and code) that works as plain pages without JavaScript. Jobs now record what they run on (`target_kind`, added to old databases on start-up). Reboot, shut down, restart and stop of containers, VMs and LXCs now need your password and a code, there is a Reboot / Shut down page for a whole host over SSH, and a scheduled power job must carry proof that someone confirmed it, or the engine refuses to run it.
- **P3** update popup: opens as a modal over the current page (no navigation; the same link is a plain page without JavaScript). Left pane: what will update with its commands, and the login. Right pane: **Update now** (default, needs only your session) or **Arm an update** (one time, calendar and clock, password and code). The Schedule choice is gone from the popup; recurring schedules live in Automation. After you start, the commands and a live log show in the popup.
- **P1** live job log: the page no longer reloads. A job's log streams line by line (`/jobs/{id}/stream`, `livelog.js`), resumes after a dropped connection, and secrets are redacted when stored and when sent. CSP gains `connect-src 'self'`.

### Added
- **Update now from the dashboard**: job engine, one-job-at-a-time, rollback, health checks, maintenance windows, stored logins and Proxmox backup and snapshot guards (#37).
- **Update sheet** with Now, Arm for a time and Schedule, host-key scan on submit (#39, #45).
- **Overview as a widget board**: gallery, per-widget settings, presets, lock, export and import (#40). Hover detail cards (#38).
- Left rail with a pin toggle and one **Customise** popover (#36); icon-rail redesign with merged pages (#30, #33); grouped Systems and Automation pages (#35).
- Explicit container updates, live status and a re-check after every change (#47).

### Fixed
- **Customise overview**: widgets cannot be made shorter than their content (the Health summary no longer spills over the row below), the "narrow screen" note only shows on narrow screens; moves and resizes that were not saved yet are kept when you add, remove or change a widget or lock the layout; tiles below a moved one fall back into the gaps; phones no longer show a drag mode that cannot work; an "unsaved" notice and a leave-page warning.

### Changed
- Updating moved off the Systems page (#43). The Overview follows checks and patch jobs (#44).
- Password and passphrase length limits removed for credentials (#29).
- Clearer arming and login errors: sudo, keyboard-interactive login, refused login (#31, #32, #41, #42). Host key scanned on Connect (#28).
- Docs: real CSP, the two small scripts, update dialog, where pages moved (#46).

### Fixed
- Red `main` after the redesign (#34).

## 2026-12-19

### Added
- **Lighthouse** (renamed from updmon, #7 to #9), modern light and dark UI, daily snapshots (#5, #6).
- Customisable tiles, refresh interval (#10); app launcher tiles and widgets (#13).
- Opt-in Docker start, stop and restart (#11, #14); Proxmox VM and LXC power (#15).
- Scheduled tasks (#18), saved SSH scripts (#20), board settings with drag and drop (#21), Status page (#22).
- Console-style sidebar (#19), new logo (#25, #26, #27).

### Fixed
- Alert floods, replay race, scheduler and shutdown bugs (#1 to #4); skipped nightly scan (#12); probe-cache race on `main` (#24); compose joins `lighthouse-net` (#16).

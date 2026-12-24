# The dashboard page: the collected data (data.json) -> one self-contained HTML page. $now is the time ages are
# counted from. The part up to the checks list also yields checks.json (render.go).

def blocks_kind: IN("needs-you", "needs-refining", "unknown", "parked", "reporter");
def blocker_kind:
  ((.labels // []) | map(if type == "object" then (.name // "") else . end | ascii_downcase)) as $l
  | ((.status // "") | if type == "object" then (.name // "") else . end | ascii_downcase) as $s
  | if ((.state // "open") | ascii_downcase) == "closed" then "closed"
    elif $l | index("live-check") then "live-check"
    elif $l | index("pending-verification") then "reporter"
    elif any($l[]; IN("deferred", "parked")) then "parked"
    elif any($l[]; IN("human", "decision", "discussion", "stuck")) or (.stuck // false) or ((.title // "") | test("^Decide:"; "i")) then "needs-you"
    elif any($l[]; . == "spike") or (.outside // false) then "needs-refining"
    elif .unread // false then "unknown"
    elif $s | IN("todo", "ready", "in progress", "in review") then "queue-wait"
    elif (.inherited // null) != null and (.inherited | blocks_kind) then .inherited
    else "needs-refining" end;
def ticket_block_kind:
  [.[] | blocker_kind] as $k
  | first(("needs-you", "needs-refining", "unknown", "parked", "reporter", "queue-wait", "live-check") as $x | select($k | index($x)) | $x) // "none";
def watcher_problem($now):
  if (.enabled | not) then "disabled" elif .state == "fail" then "failed"
  elif .at != null and (($now | fromdateiso8601) - (.at | fromdateiso8601)) > 168 * 3600 then "silent" else null end;
def watcher_text($p): "watcher \(.file).yml " + {disabled: "is disabled", failed: "failed its last run", silent: "completed no run for 7 days"}[$p]
  + (if .url then " (\(.url))" else "" end);
def watcher_fix($p; $repo):
  if $p == "disabled" then "gh workflow enable \(.file).yml -R \($repo)"
  elif $p == "failed" then "repair what failed in that run, then re-run it"
  elif .file == "sonar-findings" then "gh workflow run sonar-findings.yml -R \($repo)"
  else "run any pipeline it watches (gh workflow run <pipeline>.yml -R \($repo)); the watcher runs when that completes" end;
def config_problems: [
  (if .setup.watcher == "bad" then "no pipeline-bug.yml watcher" elif .setup.watcher == "unreadable" then "its pipeline-bug.yml watcher can not be read" else empty end),
  (if ((.setup.unwatched // []) | length) > 0 then "pipeline-bug.yml does not watch \(.setup.unwatched | join(", "))" else empty end),
  (if .setup.sonar == "bad" then "no sonar-findings.yml watcher" else empty end),
  (if ((.setup.missingLabels // []) | length) > 0 then "missing labels \(.setup.missingLabels | join(", "))" else empty end) ];
def setup_problems($now): config_problems + [.watchers[]? | watcher_problem($now) as $p | select($p != null) | watcher_text($p)];
def e: tostring | @html;
def hours($t): (($now | fromdateiso8601) - ($t | fromdateiso8601)) / 3600;
def ago($t): hours($t) as $h | if $h < 1 then "\($h * 60 | floor) min" elif $h < 48 then "\($h | floor) h" else "\($h / 24 | floor) d" end;
def iss($r; $n): "https://github.com/\($r)/issues/\($n)";
def short: sub("^[^/]+/"; "");
def plural($n; $w): "\($n) \($w)\(if $n == 1 then "" else "s" end)";
def cmd($c): "<code>\($c | e)</code>";
def st: (.status // "") | ascii_downcase;
def tick: {ref: "\(.repo | short)#\(.n)", url: iss(.repo; .n), title, note: ago(.updated)};
def tlist($rows): "<ul class=\"t\">" + ([$rows[] | "<li><a href=\"\(.url | e)\">\(.ref | e)</a> \(.title | e)<span class=\"age\(if .over then " over" else "" end)\">\(.note // "" | e)</span></li>"] | join("")) + "</ul>";
. as $d
| [$d.repos[] | . as $r | .issues[] | select(.run | not) | . + {repo: $r.repo}] as $tk
# The derived `blocked` sub-status: the blocker-kind rule above (optivem/claude-skills#811)
# over the open blockers, with their statuses from the tickets read. A blocker that is itself blocked passes on its own
# kind down the chain (inherited, cycle-safe), and one in a repo the build did not read is unread: unknown
# (optivem/claude-skills#885). blockKind: needs-you, needs-refining (also a blocked ticket whose blockers could not be
# read), unknown, parked (behind deferred work), queue-wait (every blocker Ready or In progress: not blocked) or
# live-check (only live checks: never blocks). chainBlocked: the ticket is held and counts as Blocked (needs-you,
# needs-refining or unknown); a parked ticket is held too but waits on a deferral by the user: its own grey line.
# reporter: behind a ticket that waits for its reporter (optivem/gh-optivem#601), held like a parked one.
| ($tk | map({key: "\(.repo)#\(.n)", value: .}) | from_entries) as $byRef
| ([$d.repos[].repo]) as $read
| def bkind($seen):
    if .blocked | not then null
    elif (.blockers // []) | length == 0 then "needs-refining"
    else [.blockers[] | . as $b | $byRef[$b.ref] as $x
        | {status: (if $x then $x.status else null end), labels: (($b.labels // []) + (if $x then $x.labels // [] else [] end)),
           stuck: (if $x then $x.stuck // false else false end),
           unread: (($b.ref | sub("#[0-9]+$"; "")) as $r | any($read[]; . == $r) | not),
           inherited: (if $x and $x.blocked and (any($seen[]; . == $b.ref) | not) then ($x | bkind($seen + [$b.ref])) else null end)}]
      | ticket_block_kind end;
  ($tk | map(. + {blockKind: bkind(["\(.repo)#\(.n)"])})
  | map(. + {held: ((.blockKind // "none") | blocks_kind), chainBlocked: ((.blockKind // "none") | blocks_kind and . != "parked" and . != "reporter"), liveCheck: ((.labels // []) | index("live-check") != null)})) as $tk
# A pending-verification ticket is fixed and waits for its reporter to confirm (optivem/gh-optivem#601): no open work,
# so it is left out of every check and count and listed in its own row.
| ($tk | map(select((.labels // []) | index("pending-verification") != null))) as $waiting
| ($tk | map(select((.labels // []) | index("pending-verification") == null))) as $tk
# How long a stuck ticket has been stuck (optivem/claude-skills#717): since its last Stuck: / Not refined: comment, else its
# last update; `over` past the stuckFlagHours setting.
| ($d.stuckHours // 4) as $sh
| ($tk | map(if .stuck then (.stuckSince // .updated) as $s | . + {since: $s, over: (hours($s) > $sh)} else . end)) as $tk
| ($tk | map(select(.status == null))) as $intake
| ($tk | map(select(st == "backlog"))) as $backlog
| ($tk | map(select(st == "todo"))) as $ready
| ($tk | map(select(st == "in progress"))) as $prog
| ($tk | map(select(st == "in review"))) as $review
| ([$d.repos[] | select(setup_problems($now) | length > 0)]) as $setupBad
| ($d.repos | map(select((.errors | length) > 0))) as $readBad
# A watcher is broken (disabled, last run failed) or stale (its last completed run is over 7 days old): the repo is then not watched, and a dead watcher looks like "all green" (optivem/claude-skills#696).
| ([$d.repos[] | . as $r | .watchers[] | watcher_problem($now) as $p | select($p != null)
    | . + {repo: $r.repo, problem: $p, stale: ($p == "silent")}]) as $wBad
| ([$d.repos[] | .watchers | length] | add // 0) as $wAll
| ([$d.repos[] | . as $r | .pipelines[] | select(.state == "fail") | . as $p
    | . + {repo: $r.repo, ticket: ([$r.issues[] | select(.pipelineRed) | select((.title | ascii_downcase) as $t
        | ($t | contains($p.file | ascii_downcase)) or ($t | contains($p.name | ascii_downcase)))] | first)}]) as $red
| ($red | map(select(.ticket == null))) as $untracked
| ($d.runs | map(select(hours(.updated) > $d.runStaleHours))) as $staleRuns
| ($prog | map(select(hours(.updated) > $d.ipStaleHours))) as $staleIp
| ([$d.repos[] | .repo as $r | (.closedStuck // [])[] | . + {repo: $r}]) as $closedStuck
# A live-check ticket (optivem/claude-skills#811) is never on you nor blocked: it has its own grey line.
| ($tk | map(select((.deferred | not) and (.liveCheck | not) and (.decision or .human or (st == "in review") or .stuck)))) as $onYou
| ($onYou | map(select(.stuck))) as $wStuck
| ($wStuck | map(select(.over))) as $wOver
| ($onYou | map(select(.decision or .human or (st == "in review")))) as $wAsk
# Blocked lists each ticket once (optivem/claude-skills#799): on you, or on another ticket that needs you or refining
# (optivem/claude-skills#811); a queue wait (blocker Ready or In progress) and the live checks are grey lines, not Blocked.
| ($tk | map(select(.blocked and (.liveCheck | not) and (. as $x | $onYou | any(.repo == $x.repo and .n == $x.n) | not)))) as $behind
| ($behind | map(select(.chainBlocked))) as $onOther
| ($behind | map(select(.blockKind == "queue-wait"))) as $queue
| ($behind | map(select(.blockKind == "parked" and (.deferred | not)))) as $parkedBehind
| ($tk | map(select(.liveCheck and (.deferred | not)))) as $live
# A P0 ticket that waits on the user (optivem/claude-skills#766): human, stuck or decision, or a Pipeline red: Bug blocked by a human ticket.
| ($tk | map(select((.deferred | not) and (.labels | index("p0") != null)
    and (.liveCheck | not) and (.decision or .human or .stuck or (.pipelineRed and .blockKind == "needs-you"))))) as $wP0
| ($tk | map(select(.deferred and (.notBefore == null or ((.notBefore | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}$")) and .notBefore <= ($now[:10])))))) as $due
| ($tk | map(select(.blockKind == "reporter" and (.deferred | not)))) as $behindReporter
| [
  {nm: "Setup", s: (if ($setupBad | length) + ($readBad | length) > 0 then "red" else "green" end),
   one: ((if ($setupBad | length) > 0 then "\($setupBad | length) of \($d.repos | length) repos need setup" else "All \($d.repos | length) repos set up" end)
        + (if ($readBad | length) > 0 then "; \($readBad | length) could not be fully read" else "" end)),
   fix: (if ($setupBad | length) == 1 then cmd("/optivem:setup --repo \($setupBad[0].repo | short)") elif ($setupBad | length) > 1 then cmd("/optivem:setup") else null end),
   body: (if ($setupBad | length) + ($readBad | length) == 0 then null else
     (if ($setupBad | length) == 0 then "" else
       "<table class=\"g\"><tr><th>Repo</th><th>Pipeline watcher</th><th>Sonar watcher</th><th>Labels</th><th>Fix</th></tr>"
       + ([$setupBad[] | . as $r | def broken($f): [$wBad[] | select(.repo == $r.repo and .file == $f) | {disabled: "is disabled", failed: "failed its last run", silent: "completed no run for 7 days"}[.problem]] | first;
          "<tr><td>\(.repo | e)</td><td>"
          + (if .setup.watcher == "bad" then "<b class=\"bad\">missing</b>" elif .setup.watcher == "unreadable" then "<b class=\"bad\">can not be read</b>" elif (.setup.unwatched | length) > 0 then "<b class=\"bad\">does not watch \(.setup.unwatched | join(", ") | e)</b>" elif broken("pipeline-bug") then "<b class=\"bad\">\(broken("pipeline-bug"))</b>" elif .setup.watcher == "na" then "–" else "ok" end)
          + "</td><td>\(if .setup.sonar == "bad" then "<b class=\"bad\">missing</b>" elif broken("sonar-findings") then "<b class=\"bad\">\(broken("sonar-findings"))</b>" elif .setup.sonar == "na" then "–" else "ok" end)</td><td>"
          + (if ((.setup.missingLabels // []) | length) > 0 then "<b class=\"bad\">missing \(.setup.missingLabels | join(", ") | e)</b>" else "ok" end)
          + "</td><td>\(cmd("/optivem:setup --repo \(.repo | short)"))</td></tr>"] | join("")) + "</table>" end)
     + ([$readBad[] | "<p class=\"bad\">\(.repo | e): \(.errors | join("; ") | e)</p>"] | join("")) end)},
  {nm: "Watchers", s: (if ($wBad | length) + ($untracked | length) > 0 then "red" else "green" end),
   one: ((if ($wBad | length) > 0 then "\($wBad | length) of \($wAll) watchers failing" else "All \($wAll) watchers passing" end)
        + (if ($untracked | length) > 0 then "; \(plural($untracked | length; "red pipeline")) with no ticket" else "" end)
        + (if ($wBad | length) > 0 then "; \(plural($wBad | map(.repo) | unique | length; "repo")) not watched" else "" end)),
   fix: ([(if ($wBad | length) > 0 then "<a href=\"\($wBad[0].url // "https://github.com/\($wBad[0].repo)/actions" | e)\">Open its last run</a>" else empty end),
          ($untracked[] | cmd("/optivem:create --priority P0 \(.url)"))] | if length == 0 then null else join(" · ") end),
   body: (if ($wBad | length) + ($untracked | length) == 0 then null else
     "<ul class=\"t\">" + ([$wBad[] | "<li>\(.repo | e): <a href=\"\(.url // "https://github.com/\(.repo)/actions" | e)\">\(.file | e).yml</a> "
         + (if .stale then "last ran \(ago(.at)) ago: not watched" elif .enabled then "failed its last run: not watched" else "is disabled, not watched: <code>gh workflow enable \(.file | e).yml -R \(.repo | e)</code>" end) + "</li>"] | join(""))
     + ([$untracked[] | "<li>\(.repo | e): <a href=\"\(.url | e)\">\(.name | e)</a> is red and no open Pipeline red ticket names it: its watcher missed it</li>"] | join("")) + "</ul>" end)},
  {nm: "Trunk", s: (if ($red | length) > 0 then "red" else "green" end),
   one: (if ($red | length) == 0 then "Every pipeline read is green"
         else "\(plural([$red[].repo] | unique | length; "repo")) red, \($red | map(select(.ticket != null)) | length) of \($red | length) red pipelines with a fix ticket" end),
   fix: (if ($red | length) > 0 then cmd("/optivem:fix-pipelines") else null end),
   body: (if ($red | length) == 0 then null else
     "<ul class=\"t\">" + ([$red[] | "<li>\(.repo | e): <a href=\"\(.url | e)\">\(.name | e)</a> red for \(ago(.at))"
       + (if .ticket then " · <a href=\"\(iss(.repo; .ticket.n) | e)\">\(.repo | short | e)#\(.ticket.n)</a>" else " · no ticket" end) + "</li>"] | join("")) + "</ul>" end)},
  {nm: "Blocked", s: (if ($wP0 | length) > 0 then "red" elif ($onYou | length) + ($onOther | length) > 0 then "yellow" else "green" end),
   one: ((if ($wP0 | length) > 0 then "P0 waits on you: \($wP0 | map("\(.repo | short)#\(.n)") | join(", ")), run /optivem:fix-pipelines; " else "" end)
        + if ($onYou | length) + ($onOther | length) == 0 then "Nothing blocked"
         else "\(plural($onYou | length + ($onOther | length); "ticket")): on you \($onYou | length) (\($onYou | map(select(.decision)) | length) decision, \($onYou | map(select(.human and (.decision | not))) | length) human, \($onYou | map(select((st == "in review") and (.decision | not) and (.human | not))) | length) review, \($onYou | map(select(.stuck and (.decision | not) and (.human | not) and (st != "in review"))) | length) stuck"
           + (if ($wOver | length) > 0 then ", \($wOver | length) over \($sh) h" else "" end)
           + "); on another ticket \($onOther | length) (\($onOther | map(select(.blockKind == "needs-you")) | length) waiting on a ticket that needs you, \($onOther | map(select(.blockKind == "needs-refining")) | length) waiting on an unrefined ticket\($onOther | map(select(.blockKind == "unknown")) | length | if . > 0 then ", \(.) waiting on a ticket in a repo not read" else "" end))" end),
   fix: (if ($wP0 | length) > 0 then cmd("/optivem:fix-pipelines")
         else ([if ($onYou | length) > 0 or ($onOther | any(.blockKind == "needs-you")) then cmd("/optivem:unblock") else empty end,
                if ($onOther | any(.blockKind == "needs-refining")) then cmd("/optivem:refine") else empty end] | if length == 0 then null else join(" · ") end) end),
   info: [(if ($queue | length) > 0 then {one: "\(plural($queue | length; "ticket")) waiting on the queue (a Ready or In progress ticket): nothing to do", fix: cmd("/optivem:implement"),
             body: tlist([$queue | sort_by(.updated)[] | ((.blockers // []) | map(.ref | short) | join(", ")) as $by | tick | .note = "waiting on a Ready ticket\(if $by != "" then " (\($by))" else "" end) · \(.note)"])} else empty end),
          (if ($parkedBehind | length) > 0 then {one: "\(plural($parkedBehind | length; "ticket")) parked behind deferred work: nothing to do until you un-defer it", fix: null,
             body: tlist([$parkedBehind | sort_by(.updated)[] | ((.blockers // []) | map(.ref | short) | join(", ")) as $by | tick | .note = "behind deferred work\(if $by != "" then " (\($by))" else "" end) · \(.note)"])} else empty end),
          (if ($live | length) > 0 then {one: "\(plural($live | length; "live check")) to verify", fix: cmd("/optivem:unblock"),
             body: tlist([$live | sort_by(.updated)[] | tick])} else empty end)],
   body: (if ($onYou | length) + ($onOther | length) == 0 then null else
     (if ($onYou | length) > 0 then "<p><b>On you</b></p>" + tlist(
       [$wOver | sort_by(.since)[], ($wStuck | map(select(.over | not)) | sort_by(.since)[]) | . as $x | tick
         | .note = "stuck \(ago($x.since)) · /optivem:refine \($x.repo)#\($x.n)" | .over = $x.over]
       + [$onYou | map(select((.stuck | not) and ((.human and (.decision | not)) | not))) | sort_by(.updated)[] | tick]) else "" end)
     + ((([$onYou[] | select((.stuck | not) and .human and (.decision | not) and (.held | not))] | length) > 0) as $any
       | if $any then "<p><b>You can do now</b></p>" + tlist([$onYou | map(select((.stuck | not) and .human and (.decision | not) and (.held | not))) | sort_by(.updated)[] | tick]) else "" end)
     + ((([$onYou[] | select((.stuck | not) and .human and (.decision | not) and .held)] | length) > 0) as $any
       | if $any then "<p><b>Waiting on a blocker</b></p>" + tlist([$onYou | map(select((.stuck | not) and .human and (.decision | not) and .held)) | sort_by(.updated)[] | ((.blockers // []) | map(.ref | short) | join(", ")) as $by | tick | .note = "waiting on \($by) · \(.note)"]) else "" end)
     + (if ($onOther | length) > 0 then "<p><b>On another ticket</b></p>" + tlist([$onOther | sort_by(.updated)[] | ({"needs-you": "waiting on a ticket that needs you", "unknown": "waiting on a ticket in a repo not read (status unknown)"}[.blockKind] // "waiting on an unrefined ticket") as $k
       | ((.blockers // []) | map(.ref | short) | join(", ")) as $by | tick | .note = "\($k)\(if $by != "" then " (\($by))" else "" end) · \(.note)"]) else "" end) end)},
  {nm: "Stale", s: (if ($staleRuns | length) + ($staleIp | length) + ($closedStuck | length) > 0 then "yellow" else "green" end),
   one: ((if ($staleRuns | length) + ($staleIp | length) + ($closedStuck | length) == 0 then "No run or ticket idle"
         else ([if ($staleRuns | length) > 0 then "\(plural($staleRuns | length; "run")) idle" else empty end,
                if ($staleIp | length) > 0 then "\(plural($staleIp | length; "ticket")) In progress idle" else empty end,
                if ($closedStuck | length) > 0 then "\(plural($closedStuck | length; "closed ticket")) still labelled stuck" else empty end] | join(", ")) end)
        + (if $d.runsError != "" then "; runs not read" else "" end)),
   fix: (if ($staleRuns | length) + ($staleIp | length) > 0 then cmd("/optivem:triage") + " (the next " + cmd("/optivem:implement") + " clears them too)" else null end),
   body: (if ($staleRuns | length) + ($staleIp | length) + ($closedStuck | length) == 0 then null else
     tlist([$staleRuns[] | {ref: (.ref | short), url: iss(.ref | sub("#.*"; ""); .ref | sub(".*#"; "")), title: "\(.title) (\(.done)/\(.total))", note: "idle \(ago(.updated))"}]
           + [$staleIp[] | tick | .note = "idle \(.note)"]
           + [$closedStuck[] | {ref: "\(.repo | short)#\(.n)", url: iss(.repo; .n), title,
               note: "closed \(ago(.closed)) ago: reopen it (gh issue reopen \(.n) -R \(.repo)) or drop the label (gh issue edit \(.n) -R \(.repo) --remove-label stuck)"}]) end)},
  {nm: "Not triaged", s: (if ($intake | length) > 0 then "yellow" else "green" end),
   one: (if ($intake | length) > 0 then "\(plural($intake | length; "ticket")) with no status" else "Every ticket has a status" end),
   fix: (if ($intake | length) > 0 then cmd("/optivem:triage") else null end), body: null},
  {nm: "Deferred", s: (if ($due | length) > 0 then "yellow" else "green" end),
   one: (if ($due | length) > 0 then "\(plural($due | length; "deferred ticket")) due or with no Not before line" else "None due" end),
   fix: (if ($due | length) > 0 then cmd("/optivem:triage") else null end),
   body: (if ($due | length) == 0 then null else tlist([$due[] | (if .notBefore then "due \(.notBefore)" else "no Not before" end) as $k | tick | .note = $k]) end)},
  (if ($waiting | length) + ($behindReporter | length) == 0 then empty else
  {nm: "Waiting for the reporter", s: "green",
   one: "\(plural($waiting | length; "ticket")) waiting for the reporter to confirm: nothing to do\(if ($behindReporter | length) > 0 then "; \($behindReporter | length) waiting on such a ticket" else "" end)",
   fix: null,
   body: tlist([$waiting | sort_by(.pendingSince // "")[] | (.assignees // []) as $a | (.pendingSince // null) as $s | tick
             | .note = "\(if ($a | length) > 0 then $a | join(", ") else "no assignee" end) · \(if $s then plural(hours($s) / 24 | floor; "day") else "days unknown" end)"]
           + [$behindReporter | sort_by(.updated)[] | ((.blockers // []) | map(.ref | short) | join(", ")) as $by | tick
             | .note = "waiting on a ticket that waits for its reporter\(if $by != "" then " (\($by))" else "" end) · \(.note)"])} end),
  {nm: "To refine", s: (if ($ready | length) < $d.readyLow then "yellow" else "green" end),
   one: (if ($ready | length) < $d.readyLow then "\($ready | length) Ready, below \($d.readyLow)" else "\($ready | length) Ready is enough for now" end),
   fix: (if ($ready | length) < $d.readyLow then cmd("/optivem:refine") else null end), body: null},
  {nm: "Ready to build", s: (if ($ready | length) > 0 and ($prog | length) == 0 then "yellow" else "green" end),
   one: (if ($prog | length) > 0 then "\($prog | length) In progress, \($ready | length) Ready"
         elif ($ready | length) > 0 then "\(plural($ready | length; "ticket")) Ready, nobody working on one" else "Nothing Ready" end),
   fix: (if ($ready | length) > 0 and ($prog | length) == 0 then cmd("/optivem:implement") else null end),
   body: (if ($ready | length) + ($prog | length) == 0 then null else
     "<table class=\"g\"><tr><th>Repo</th><th>Ready</th><th>In progress</th></tr>" + ([$d.repos[] | .repo as $r
       | [$ready[] | select(.repo == $r)] as $a | [$prog[] | select(.repo == $r)] as $b | select(($a | length) + ($b | length) > 0)
       | "<tr><td>\($r | e)</td><td>\($a | length)</td><td>\($b | length)</td></tr>"] | join("")) + "</table>" end)}
  ] as $checks
| ($checks | map(select(.s == "red")) | length) as $nr | ($checks | map(select(.s == "yellow")) | length) as $ny
| (if $nr > 0 then "\(plural($nr; "check")) red" elif $ny > 0 then "\(plural($ny; "check")) waiting on you" else "All clear" end) as $headline
| def bar($xs): {n: ($xs | length), plain: ($xs | map(select((.deferred or .blockKind == "parked" or .blockKind == "reporter" or .decision or .human or .stuck or .chainBlocked) | not)) | length),
    deferred: ($xs | map(select(.deferred or ((.decision or .human or .stuck) | not) and (.blockKind == "parked" or .blockKind == "reporter"))) | length), dh: ($xs | map(select((.deferred | not) and (.decision or .human))) | length),
    stuck: ($xs | map(select((.deferred | not) and ((.decision or .human) | not) and .stuck)) | length),
    blocked: ($xs | map(select((.deferred | not) and ((.decision or .human or .stuck) | not) and .chainBlocked)) | length)};
  def seg($b): [["plain", $b.plain], ["deferred", $b.deferred], ["dh", $b.dh], ["blocked", $b.blocked], ["stuck", $b.stuck]] | map(select(.[1] > 0));
  def segname: {plain: "plain", deferred: "deferred", dh: "decision / human", blocked: "blocked", stuck: "stuck"}[.];
([[$d.runs[], $d.runsClosed[]][] | {(.ref): .title}] | add // {}) as $rt
| ([$d.repos[] | . as $r | (.rounds // [])[] | . as $t
    | ([$t.runs[] | select(($rt[.] // "") | startswith("Refine run"))] | length) as $pa
    | $t + {repo: $r.repo, passes: $pa, total: ($t.returns + $t.stuck + $pa)}]) as $rounds
| def avg($k): if ($rounds | length) == 0 then 0 else ($rounds | map(.[$k]) | add) / ($rounds | length) * 10 | round / 10 end;
[["No status", $intake, "not triaged"], ["Backlog", $backlog, ""], ["Ready", $ready, ""], ["In progress", $prog, "nothing pulling"], ["In review", $review, ""]] as $cols
| "<!doctype html>
<html lang=\"en\"><head><meta charset=\"utf-8\">
<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">
<meta name=\"color-scheme\" content=\"light dark\">
<base target=\"_blank\">
<title>Optivem Flow · \($headline | e)</title>
<style>
:root{color-scheme:light dark;--bg:#fff;--fg:#14171f;--mut:#667085;--line:#e4e7ec;--card:#f8f9fb;--bad:#d92d20;--warn:#f79009;--ok:#12b76a}
@media(prefers-color-scheme:dark){:root{--bg:#0f1218;--fg:#e8eaf0;--mut:#98a2b3;--line:#262b36;--card:#171b24}}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.45 system-ui,-apple-system,\"Segoe UI\",Roboto,sans-serif}
main{max-width:1000px;margin:0 auto;padding:28px 20px 48px}a{color:inherit;text-decoration-color:var(--mut)}
header{display:flex;justify-content:space-between;align-items:baseline;gap:12px;flex-wrap:wrap}
h1{font-size:28px;margin:0}h2{font-size:15px;margin:30px 0 8px;color:var(--mut);text-transform:uppercase;letter-spacing:.06em}
.stale{margin:12px 0 0;padding:10px 14px;border:1px solid var(--warn);border-radius:8px;background:color-mix(in srgb,var(--warn) 14%,transparent);font-weight:600}.stale a{margin-left:8px}.rstrip{position:sticky;top:0;z-index:5;display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin:12px 0 0;padding:8px 14px;border:1px solid var(--line);border-radius:8px;background:var(--card);font-variant-numeric:tabular-nums}.rstrip[hidden]{display:none}#prog{flex:0 0 160px;width:160px;height:8px;accent-color:var(--warn)}
.sub,.age,footer{color:var(--mut)}.sub{margin:4px 0 0}.age{margin-left:8px;font-size:13px}.age.over{color:var(--warn);font-weight:600}
.tally{display:flex;gap:14px;margin:14px 0 0;font-weight:600}
.dot{display:inline-block;width:12px;height:12px;border-radius:50%;margin-right:6px;vertical-align:-1px}
.red{background:var(--bad)}.yellow{background:var(--warn)}.green{background:var(--ok)}.bad{color:var(--bad)}
.chk{border-top:1px solid var(--line)}.chk>summary,.chk>div:not(.det){display:grid;grid-template-columns:28px 160px minmax(0,1fr) fit-content(45%);gap:10px;align-items:center;padding:10px 0;list-style:none}
.chk>summary{cursor:pointer}.chk>summary::-webkit-details-marker{display:none}.num{color:var(--mut)}.nm{font-weight:600}
.more{color:var(--mut);font-size:13px}code{font:13px ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--card);border:1px solid var(--line);border-radius:5px;padding:2px 6px}
.det{display:block;padding:0 0 12px 38px;overflow-wrap:anywhere}.chk code{overflow-wrap:anywhere}ul.t{margin:0;padding-left:18px}ul.t li{margin:2px 0}
table{border-collapse:collapse;width:100%}th,td{padding:6px 8px;border-top:1px solid var(--line);text-align:right;font-variant-numeric:tabular-nums}
th:first-child,td:first-child{text-align:left}th{color:var(--mut);font-weight:600;font-size:13px}table.g th,table.g td{text-align:left}
.flow{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px}.col{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px}
.col .v{font-size:26px;font-weight:700}.col .l{font-weight:600}.col .s{color:var(--mut);font-size:12px;margin-top:4px}
.sb{display:flex;height:8px;border-radius:4px;overflow:hidden;background:var(--line);margin-top:8px}
.gdot{display:inline-block;width:12px;height:12px;border-radius:50%;margin-right:6px;vertical-align:-1px;background:var(--mut)}.one.info{color:var(--mut)}
.plain{background:#5fd39a}.deferred{background:#8fa0bf}.dh{background:#ffc04d}.stuck{background:#ff5c95}.blocked{background:#b18cf2}
.key{display:flex;flex-wrap:wrap;gap:14px;color:var(--mut);font-size:13px;margin:8px 0}.key i{display:inline-block;width:10px;height:10px;border-radius:2px;margin-right:5px}
footer{margin-top:32px;font-size:13px}.calls{margin-top:10px}.calls summary{cursor:pointer}.calls pre{font:12px ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap;word-break:break-all;background:var(--card);border:1px solid var(--line);border-radius:8px;padding:10px;max-height:420px;overflow:auto}
@media(max-width:640px){main{padding:20px 14px 40px}h1{font-size:24px}.tally{flex-wrap:wrap}.chk>summary,.chk>div:not(.det){grid-template-columns:minmax(0,1fr);gap:4px}.num{display:none}.det{padding-left:0}table{display:block;overflow-x:auto}.flow{grid-template-columns:repeat(auto-fit,minmax(120px,1fr))}.rstrip #prog{flex-basis:100%;width:100%}}
</style></head><body><main>
<header><h1>Optivem Flow</h1></header>
<p class=\"sub\">\($headline | e) · \($d.scope | e) · <span id=\"built\" data-gen=\"\($d.generated | e)\">built \($d.generated | e)</span>" + (if $d.track != "" and $d.track != "none" then " · <a id=\"refresh\" href=\"https://github.com/\($d.track | e)/actions/workflows/dashboard.yml\" target=\"_blank\" rel=\"noopener\">Refresh now</a>" else "" end) + "</p>
<div id=\"rstrip\" class=\"rstrip\" hidden><b id=\"wait\"></b><progress id=\"prog\" hidden data-secs=\"\($d.refreshSecs // "")\" data-why=\"\($d.refreshError // "" | e)\" data-track=\"\(if $d.track != "" and $d.track != "none" then $d.track else "" end | e)\"></progress></div>
<div id=\"stale\" class=\"stale\" hidden data-now=\"\($d.now | e)\" data-hours=\"\($d.staleHours // 2)\">This dashboard is outdated: built <span id=\"staleAge\"></span> ago, more than \($d.staleHours // 2) h." + (if $d.track != "" and $d.track != "none" then " <a id=\"staleRefresh\" href=\"https://github.com/\($d.track | e)/actions/workflows/dashboard.yml\" target=\"_blank\" rel=\"noopener\">Refresh now</a>" else "" end) + "</div>
<script>(function(){var k=\"optivem-refresh\",w=document.getElementById(\"wait\"),g=document.getElementById(\"built\").dataset.gen,a=document.getElementById(\"refresh\"),s=document.getElementById(\"stale\");
if(s){var b=Date.parse(s.dataset.now),h=+s.dataset.hours,m=(Date.now()-b)/60000;if(b&&h>0&&m>h*60){document.getElementById(\"staleAge\").textContent=m<2880?Math.floor(m/60)+\" h\":Math.floor(m/1440)+\" d\";s.hidden=false}}
var r=document.getElementById(\"rstrip\"),p=document.getElementById(\"prog\"),est=p.dataset.secs?(+p.dataset.secs+30)*1000:0,iv=0,tr=p.dataset.track,st=null;
function check(){var t=+localStorage.getItem(k);if(!t)return;if(!tr){st=\"err\";bar();return}fetch(\"https://api.github.com/repos/\"+tr+\"/actions/workflows/dashboard.yml/runs?per_page=5\",{cache:\"no-store\"}).then(function(r){if(!r.ok)throw r.status;return r.json()}).then(function(j){var x=(j.workflow_runs||[]).filter(function(u){return Date.parse(u.created_at)>=t-60000})[0];st=!x?\"none\":x.status===\"completed\"?{done:x.conclusion||\"completed\",url:x.html_url}:x.status===\"in_progress\"?{t0:Date.parse(x.run_started_at||x.created_at),url:x.html_url}:{queued:1,url:x.html_url};bar()},function(){st=\"err\";bar()})}
function say(x,u){w.textContent=x;if(u){var l=document.createElement(\"a\");l.href=u;l.textContent=\" · view the run\";w.appendChild(l)}r.hidden=!x}
function left(ms){var x=Math.ceil(ms/1000);return x<90?\"about \"+x+\" s left\":\"about \"+Math.ceil(x/60)+\" min left\"}
function bar(){var t=+localStorage.getItem(k);if(!t){p.hidden=true;clearInterval(iv);iv=0;return}
if(st===\"err\"){p.hidden=true;say(\"Cannot see the build status on GitHub\");return}
if(!st){p.hidden=true;say(\"Checking GitHub for the build…\");return}
if(st===\"none\"){p.hidden=true;say(\"Waiting for the run to show up on GitHub (click Run workflow if you haven\\u0027t)\");return}
if(st.done){p.hidden=true;say(\"The build finished (\"+st.done+\"): waiting for the new page\",st.url);return}
if(st.queued){p.hidden=true;say(\"Queued on GitHub\",st.url);return}
var el=Date.now()-st.t0;p.hidden=false;
if(est&&el<est){p.max=est;p.value=el;say(\"Running on GitHub · \"+left(est-el),st.url)}else{p.removeAttribute(\"value\");say(\"Running on GitHub\"+(est?\" · taking longer than usual\":p.dataset.why?\" (no time estimate: \"+p.dataset.why+\")\":\"\"),st.url)}}
function nap(){return typeof st===\"object\"&&st?20000:5000}
function poll(){var t=+localStorage.getItem(k);if(!t)return;if(Date.now()-t>600000){var n=st===\"none\";localStorage.removeItem(k);st=null;bar();say(n?\"No build started on GitHub: click Refresh now, then Run workflow\":\"No new page after 10 min: open the dashboard workflow runs on GitHub\");return}
check();bar();if(!iv)iv=setInterval(bar,1000);fetch(\"data.json\",{cache:\"no-store\"}).then(function(r){return r.ok?r.json():null}).then(function(j){if(j&&j.generated&&j.generated!==g){localStorage.removeItem(k);location.reload()}else setTimeout(poll,nap())},function(){setTimeout(poll,nap())})}
function go(){localStorage.setItem(k,Date.now());st=null;check();bar();if(!iv)iv=setInterval(bar,1000);setTimeout(poll,5000)}
[a,document.getElementById(\"staleRefresh\")].forEach(function(x){if(x)x.addEventListener(\"click\",go)});poll()})();</script>
<div class=\"tally\">" + ([["red", $nr], ["yellow", $ny], ["green", ($checks | map(select(.s == "green")) | length)]] | map(select(.[1] > 0) | "<span><i class=\"dot \(.[0])\"></i>\(.[1]) \(.[0])</span>") | join("")) + "</div>
<h2>Checks</h2>"
+ ([$checks | to_entries[] | .key as $i | .value as $c
   | "<span class=\"num\">\($i + 1)</span><span class=\"nm\"><i class=\"dot \($c.s)\"></i>\($c.nm | e)</span><span class=\"one\">\($c.one | e)\(if $c.body then " <span class=\"more\">· details ▸</span>" else "" end)</span><span>\($c.fix // "")</span>" as $row
   | if $c.body then "<details class=\"chk\"><summary>\($row)</summary><div class=\"det\">\($c.body)</div></details>"
     else "<div class=\"chk\"><div>\($row)</div></div>" end
   | . + ([($c.info // [])[] | "<span class=\"num\"></span><span class=\"nm\"></span><span class=\"one info\"><i class=\"gdot\"></i>\(.one | e) <span class=\"more\">· details ▸</span></span><span>\(.fix // "")</span>" as $ir
       | "<details class=\"chk\"><summary>\($ir)</summary><div class=\"det\">\(.body)</div></details>"] | join(""))] | join(""))
+ "<h2>Ticket counts</h2><div class=\"flow\">"
+ ([$cols[] | .[0] as $nm | bar(.[1]) as $b | .[2] as $why
   | "<div class=\"col\"><div class=\"v\">\($b.n)</div><div class=\"l\">\($nm | e)</div><div class=\"sb\">"
     + ([seg($b)[] | "<i class=\"\(.[0])\" style=\"flex:\(.[1])\"></i>"] | join("")) + "</div><div class=\"s\">"
     + (if (seg($b) | length) > 1 then ([seg($b)[] | "\(.[1]) \(.[0] | segname)"] | join(" · ")) elif $b.n == 0 then ($why | e) else "" end)
     + (if $nm == "Ready" and ($red | length) > 0 then "<br><b class=\"bad\">expedite: \(plural($red | length; "red pipeline"))</b>" else "" end)
     + "</div></div>"] | join(""))
+ "</div><div class=\"key\">" + (["plain", "deferred", "dh", "blocked", "stuck"] | map("<span><i class=\"\(.)\"></i>\(segname)</span>") | join("")) + "</div>"
+ "<h2>Rounds per ticket</h2><p class=\"sub\">"
+ (if ($rounds | length) == 0 then "No ticket closed in the last \($d.roundsDays) days"
   else "\(plural($rounds | length; "ticket")) closed in the last \($d.roundsDays) days · average \(avg("total")) rounds (\(avg("returns")) back to Backlog, \(avg("stuck")) stuck, \(avg("passes")) refine passes)" end)
+ "</p>"
+ (if ($rounds | map(select(.total > 0)) | length) == 0 then "" else
   "<table class=\"g\"><tr><th>Worst tickets</th><th>Back to Backlog</th><th>Stuck</th><th>Refine passes</th><th>Rounds</th></tr>"
   + ([$rounds | map(select(.total > 0)) | sort_by(-.total, .closed)[:5][] | "<tr><td><a href=\"\(.url | e)\">\(.ref | e)</a> \(.title | e)</td><td>\(.returns)</td><td>\(.stuck)</td><td>\(.passes)</td><td>\(.total)</td></tr>"] | join("")) + "</table>" end)
+ "<h2>Per repo</h2><table><tr><th>Repo</th><th>Pipelines</th><th>No status</th><th>Backlog</th><th>Ready</th><th>In progress</th><th>In review</th></tr>"
+ ([$d.repos[] | .repo as $r | .pipelines as $p
   | "<tr><td><a href=\"https://github.com/\($r | e)/issues\">\($r | e)</a></td><td>"
     + (if (.errors | length) > 0 then "<b class=\"bad\">read error</b>" elif ($p | length) == 0 then "no pipelines"
        elif any($p[]; .state == "fail") then "<b class=\"bad\">\($p | map(select(.state == "fail")) | length) red</b> of \($p | length)" else "green (\($p | length))" end) + "</td>"
     + ([$cols[] | .[1] | map(select(.repo == $r)) | length | "<td>\(.)</td>"] | join("")) + "</tr>"] | join(""))
+ "</table>
<footer>This build: \($d.calls) GitHub calls in \($d.seconds) s"
+ (if $d.rate then " · \($d.rate.left) of \($d.rate.limit) left, resets \($d.rate.reset | strftime("%H:%M")) UTC" else "" end)
+ (if $d.rerendered then " · re-rendered from saved data" else "" end)
+ " · <a href=\"calls.log\">calls.log</a>. Made by <code>gh optivem dashboard</code>: one static page, current state only, no history, no Claude session."
+ "<details class=\"calls\"><summary>The \($d.calls) GitHub calls of this build, by kind ▸</summary><table class=\"g\"><tr><th>Kind</th><th>Calls</th></tr>"
+ ([$d.callList[] | .path | if test("/actions/workflows/[0-9]+/runs") then "last run of a workflow" elif test("/actions/workflows") then "workflow list"
      elif test("state=closed&labels=run") then "closed run tickets" elif test("labels=run") then "run tickets"
      elif test("^graphql .* blockers$") then "blockers (one query per repo)" elif test("/dependencies/blocked_by") then "blockers of a ticket"
      elif test("/issues/[0-9]+/events") then "ticket events" elif test("/issues/[0-9]+/comments") then "ticket comments"
      elif test("state=closed&labels=stuck") then "closed stuck tickets" elif test("state=closed") then "closed tickets" elif test("/issues") then "open issues (per 100)" elif test("/labels") then "labels" else "other" end]
   | group_by(.) | map("<tr><td>\(.[0] | e)</td><td>\(length)</td></tr>") | join(""))
+ "</table><pre>" + ([$d.callList[] | "\(.at)  \(if .ok then "ok  " else "FAIL" end)  \(.path)"] | join("\n") | e) + "</pre></details></footer>
</main></body></html>"
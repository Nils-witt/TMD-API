# AAO

The AAO (Alarm- und Ausrückeordnung, migration `00053`) proposes units for a mission. Its catalogs are readable by every session and changed with the personal permission `aao.manage`; they are one AAO for the whole installation, whatever the scope.

| Resource | Routes |
|---|---|
| Unit types | `GET/POST /api/v1/unit-types`, `GET/PUT/PATCH/DELETE …/{id}`, `GET …/{id}/units` (the units of the units server that have the type now; 503 without one) |
| Rules | `GET/POST /api/v1/aao-rules`, `GET/PUT/PATCH/DELETE …/{id}` (the items are embedded and replaced as a whole) |
| Substitutions | `GET/POST /api/v1/aao-substitutions` (`rule=<id>` or `rule=global`), `GET/PUT/DELETE …/{id}` |
| Settings | `GET/PUT /api/v1/aao-settings` |
| Proposal | `GET /api/v1/missions/{id}/aao-proposal`, `GET …/aao-proposal/candidates?item=&offset=&limit=`, `POST /api/v1/missions/{id}/aao-assign` |

The rules:

- A **unit type** (e.g. "RTW") has one function code. A unit has the type whose code equals the function code of its tactical name exactly; a code belongs to at most one active type, so a unit has one type or none, and a unit without one is never proposed. A type in use by a rule or substitution cannot be deleted (409).
- A **rule** belongs to one mission type, at most one per type, and lists unit types with a count, in the order the proposal fills them. An optional `max_distance_m` bounds every proposed unit, substitutes included. Deleting the mission type deletes its rule. Mission type groups play no part.
- A **substitution** lets one unit of a type stand in for one unit of another, with a priority (lower first). A rule's own substitutions come before the global ones (`rule_id` null). Substitutes chain: a substitute's substitutes may stand in too, walked level by level, each type once.
- The **settings** hold the FMS statuses a unit must have to be proposed, `[1, 2]` until changed; only 1-4 and 6-8 can be chosen.
- The **proposal** needs `missions.view` and read access to the mission, which must be `open` or `in-progress`, have a type with a rule, coordinates and a connected units server; otherwise `status` says which is missing (`not_dispatchable`, `no_rule`, `no_location`, `units_unavailable`) and there are no items. Candidates are the units of the session's scope with a type, a proposable status and no active assignment to another mission, nearest first by great-circle distance, those without a position last. Each proposed unit carries `distance_m` and `accuracy_m`, the radius its position is accurate to (null when unknown), so a client can tell an unreliable distance. Units already on the mission count against the items: one the AAO assigned as a substitute for the type it stood in for, any other for the type of the function code saved at its assignment. Each item takes units of its own type first; items still short then take substitutes. `more_available` counts the further candidates, which `…/candidates` pages. The MCP tool `aao_proposal` returns the same.
- **Assigning** (`{"units":[{"unit_id","substitute_for"}],"alarm":bool}`, at most 200 units) needs `missions.edit` and assigns each unit like `POST /api/v1/mission-units`, marking it `aao_assigned` (and `aao_substitutes`). With `alarm` it alarms each unit assigned (title the mission type, the mission's address and coordinates, details the occurred event, reference the mission ID), which also needs the functional permission `units.alarm`; without it the units are assigned and reported `assigned_alarm_not_permitted`. Units are independent: the answer gives each one's outcome (`assigned`, `assigned_alarm_failed`, `assigned_alarm_not_permitted`, `failed`). A unit taken meanwhile fails; the server does not pick a replacement.
- **Alarming again** (`POST /api/v1/mission-units/{id}/alarm`, 204) sends a current assignment's unit the same alarm, whether or not the AAO assigned it (the desktop's Units in Mission offers it). It needs `units.alarm` and access to the mission; a released assignment, a closed mission or one without coordinates is 409, 503 without the units server, 502 when it refuses.

The unit types, rules, substitutions and settings are configured by holders of `aao.manage`; the proposal and assignment are used while handling a mission.

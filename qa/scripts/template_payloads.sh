#!/usr/bin/env bash
# Print the push-template payloads this run checks. They carry literal {{placeholder}}
# text, which a suite file cannot hold because {{...}} is its own interpolation syntax.
run_id="${1:?usage: template_payloads.sh <run_id>}"
printf '{"good":{"category":"incomplete_step","title":"Hi {{first_name}}","body":"Continue {{step_name}} in {{app_name}} %s"},' "$run_id"
printf '"bad":{"category":"inactivity","title":"Hello","body":"We miss you {{email}} %s"}}\n' "$run_id"

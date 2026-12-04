#!/bin/sh
# Longarm prerm: on removal (not upgrade), stop the longarmd instances and leave
# the hub (revokes the worker there, removes its credentials).
set -e
case "$1" in
  remove|purge|0) ;;
  *) exit 0 ;;
esac
# Per-user isolation's loopback rules (docs/security.md), if any.
if command -v nft >/dev/null 2>&1; then
  printf 'add table inet longarm\ndelete table inet longarm\n' | nft -f - 2>/dev/null || true
fi
command -v systemctl >/dev/null 2>&1 || exit 0
# worker instances installed as services (longarmd instance ls): stop, leave
# their hubs, remove their units
tab="$(printf '\t')"
longarmd instance units 2>/dev/null | while IFS="$tab" read -r inst unit dir user; do
  systemctl disable --now "$unit.service" || true
  if [ -n "$user" ] && [ "$user" != "root" ]; then
    su -s /bin/sh "$user" -c "longarmd leave --kill-jobs --data-dir '$dir'" || true
  else
    longarmd leave --kill-jobs --data-dir "$dir" || true
  fi
  rm -f "/etc/systemd/system/$unit.service"
  echo "Longarm: removed worker instance $inst"
done
for unit in $(systemctl list-units --all --plain --no-legend 'longarmd@*.service' 2>/dev/null | awk '{print $1}'); do
  user="${unit#longarmd@}"; user="${user%.service}"
  systemctl disable --now "$unit" || true
  su -s /bin/sh "$user" -c "longarmd leave --kill-jobs" || true
done
exit 0

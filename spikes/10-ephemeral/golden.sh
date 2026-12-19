#!/usr/bin/env bash
# golden.sh: option (b'), a per-template "golden" machine with NO project mounts, started --branchable,
# branched per task; the task's workspace and state are added to the child with `machine mount add`.
# The golden's workload is a perl listener on /tmp/expose.sock (exposed to the host at an explicit path,
# as rex: vm does for its Rex server) that answers with the hostname, to see who owns that host path after a branch.
. "$(dirname "$0")/common.sh"
G=sm-p10-g; guard golden
printf 'p10:secret-%s' $G | base64 | tr -d '\n' > "$P10/fake-token.$G"; chmod 600 "$P10/fake-token.$G"
smolvm machine create --name $G --from "$TEMPLATE" -u agent -w /workspace \
  -e USER=agent -e AGENTYARD_AGENT=$G --allow-host httpbin.org \
  --mount-socket "$P10/agents/$G.sock:/run/agentyard.sock" \
  --expose-socket "/tmp/expose.sock:$P10/agents/$G-expose.sock" \
  --secret-file "FAKE_TOKEN=$P10/fake-token.$G" --credential "fake=FAKE_TOKEN@httpbin.org" \
  --label agentyard.p10=1 --label agentyard.role=golden \
  -- perl -MIO::Socket::UNIX -e 'unlink "/tmp/expose.sock"; my $s=IO::Socket::UNIX->new(Local=>"/tmp/expose.sock",Listen=>5) or die $!; chmod 0777,"/tmp/expose.sock"; while(my $c=$s->accept){ my $h=`hostname`; print $c $h; close $c }' >/dev/null
s=$(ms); smolvm machine start --name $G --branchable >/dev/null; x $G true; echo "golden start(--branchable)+exec: $(( $(ms)-s )) ms"

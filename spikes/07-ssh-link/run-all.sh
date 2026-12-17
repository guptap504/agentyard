#!/bin/sh
# Re-run every P7 scenario. Needs the private sshd from README "Setup" on 127.0.0.1:2222.
set -e
cd "$(dirname "$0")"
go build -o bin/p7 ./cmd/p7
mkdir -p results
rm -f results/*.jsonl results/*.txt
for t in pipe ssh; do ./bin/p7 test latency -transport $t -n 1000    | tee -a results/latency.txt; done
for t in pipe ssh; do ./bin/p7 test throughput -transport $t -n 1000 | tee -a results/throughput.txt; done
./bin/p7 test large         | tee results/large.txt
./bin/p7 test inflight      | tee results/inflight.txt
./bin/p7 test deadlink      | tee results/deadlink.txt
./bin/p7 test backoff       | tee results/backoff.txt
./bin/p7 test controlmaster | tee results/controlmaster.txt
./bin/p7 test edge          | tee results/edge.txt
for s in 1 2 3; do ./bin/p7 test chaos -n 1000 -drops 50 -seed $s > results/chaos-seed$s.txt; grep VERDICT results/chaos-seed$s.txt; done
./bin/p7 test chaos -n 1000 -drops 45 -restarts 5 -seed 4 > results/chaos-restart-seed4.txt; grep VERDICT results/chaos-restart-seed4.txt

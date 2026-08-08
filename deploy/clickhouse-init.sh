#!/bin/bash
# Applies the DDL from /sql into the environment database on first ClickHouse
# init. The canonical DDL (./sql/netbouncer.sql) is written against the
# reference database name `netbouncer`; substitute the environment database
# when applying:
#   sed "s/netbouncer\b/netbouncer_${ENV}/g" netbouncer.sql | clickhouse-client --multiquery
# (busybox sed has no \b — use the two targeted substitutions below instead).
set -o errexit
set -o pipefail

for f in /sql/*.sql; do
    echo "clickhouse-init: applying $f as database $CLICKHOUSE_DB"
    sed -e "s/DATABASE IF NOT EXISTS netbouncer;/DATABASE IF NOT EXISTS ${CLICKHOUSE_DB};/" \
        -e "s/netbouncer\./${CLICKHOUSE_DB}./g" "$f" \
      | clickhouse-client \
            --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" \
            --multiquery
done

#!/bin/sh
set -eu

# 主配置放独立命名卷；数据目录仍由官方 entrypoint 初始化和校验。
config_dir=/etc/postgresql
data_dir=${PGDATA:-/var/lib/postgresql/data}
config_files="postgresql.conf pg_hba.conf pg_ident.conf"
missing=0
for file in $config_files; do
  if [ ! -s "$config_dir/$file" ]; then
    missing=1
  fi
done

if [ "$missing" -eq 1 ]; then
  source_dir=$data_dir
  generated_dir=
  # 老库直接从原数据目录取配置；全新空库则生成与当前 PG 大版本匹配的默认配置。
  if [ ! -s "$data_dir/postgresql.conf" ]; then
    generated_dir="$(mktemp -d /tmp/msr-pg-config.XXXXXX)"
    chown postgres:postgres "$generated_dir"
    su-exec postgres initdb --pgdata="$generated_dir" --auth=trust --no-instructions >/dev/null
    source_dir=$generated_dir
  fi
  for file in $config_files; do
    if [ ! -s "$config_dir/$file" ]; then
      cp "$source_dir/$file" "$config_dir/$file"
    fi
  done
  if [ -n "$generated_dir" ]; then
    # 与官方镜像一致：容器间连接使用密码认证，Unix socket 初始化仍为 trust。
    printf "\nlisten_addresses = '*'\n" >> "$config_dir/postgresql.conf"
    printf "host all all all scram-sha-256\n" >> "$config_dir/pg_hba.conf"
    rm -rf "$generated_dir"
  fi
  chown postgres:postgres "$config_dir"/postgresql.conf "$config_dir"/pg_hba.conf "$config_dir"/pg_ident.conf
fi

exec docker-entrypoint.sh postgres -D "$data_dir" \
  -c config_file="$config_dir/postgresql.conf" \
  -c hba_file="$config_dir/pg_hba.conf" \
  -c ident_file="$config_dir/pg_ident.conf"

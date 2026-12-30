check_no_replacements() {
  if grep -nE '^[[:space:]]*replace([[:space:]]|$)' go.mod || grep -nF ' => ' "$1"; then
    echo 'Unexpected Go module replacement' >&2
    return 1
  fi
}

check_client_packages() {
  if ! awk '
    $1 ~ /^github\.com\/colony-2\/jobdb(\/|$)/ &&
    $1 !~ /^github\.com\/colony-2\/jobdb\/pkg\/(jobdb(\/clientpayload)?|internal\/executionmeta)$/ { print; forbidden = 1 }
    $1 ~ /^(modernc\.org\/sqlite|github\.com\/(mattn\/go-sqlite3|jackc\/pgx|lib\/pq|fergusstrange\/embedded-postgres|ncruces\/go-sqlite3)|gorm\.io\/driver)(\/|$)/ { print; forbidden = 1 }
    END { exit forbidden }
  ' "$@"; then
    echo 'Unexpected JobDB or database-driver package in a client-only graph' >&2
    return 1
  fi
}

check_no_test_skips() {
  if grep -E '"Action":"skip".*"Test":' "$@"; then
    echo 'A named test was skipped' >&2
    return 1
  fi
}

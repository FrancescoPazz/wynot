#!/bin/sh
# Creates the project shown in the README: 19 commits over two weeks, one of
# which changes a rounding rule by accident. usage: make-project.sh <directory>
set -eu
mkdir -p "$1/src" "$1/test"
cd "$1"
git init -q -b main

commit() { # commit <days ago> <author> <message>
	when="$(($(date +%s) - $1 * 86400 - 7200)) +0000"
	git add -A
	GIT_AUTHOR_DATE=$when GIT_COMMITTER_DATE=$when GIT_AUTHOR_NAME=$2 GIT_COMMITTER_NAME=$2 \
		GIT_AUTHOR_EMAIL=demo@example.com GIT_COMMITTER_EMAIL=demo@example.com \
		git -c commit.gpgsign=false commit -qm "$3"
}

cat > package.json <<'X'
{ "name": "shop", "type": "module", "scripts": { "test": "node --test --test-reporter=./test/reporter.js" } }
X
echo loglevel=silent > .npmrc
cat > test/reporter.js <<'X'
// Failures only, one line each.
export default async function* (events) {
  let ok = 0, failed = 0;
  for await (const { type, data } of events) {
    if (data?.details?.type === "suite" || data?.name?.endsWith(".js")) continue;
    if (type === "test:pass") ok++;
    if (type === "test:fail") {
      failed++;
      const { expected, actual } = data.details.error.cause;
      yield `✖ ${data.name}: expected ${expected}, got ${actual}\n`;
    }
  }
  yield `${ok} passed, ${failed} failed\n`;
}
X
cat > src/money.js <<'X'
// Amounts are kept in cents to avoid floating point surprises.
export function toCents(amount) {
  return Math.round(amount * 100);
}

export function format(cents, currency = "EUR") {
  return `${(cents / 100).toFixed(2)} ${currency}`;
}
X
cat > src/cart.js <<'X'
import { toCents } from "./money.js";

export class Cart {
  items = [];

  add(name, price, quantity = 1) {
    this.items.push({ name, cents: toCents(price), quantity });
    return this;
  }

  get total() {
    return this.items.reduce((sum, i) => sum + i.cents * i.quantity, 0);
  }
}
X
for m in address catalog coupon customer invoice mailer order search session shipping stock tax; do
	cat > src/$m.js <<X
const defaults = { limit: 20, strict: false };

export function ${m}List(items, options = {}) {
  const { limit } = { ...defaults, ...options };
  return items.slice(0, limit);
}

export function ${m}Label(item) {
  return item.label ?? item.name ?? "unknown";
}
X
done
cat > test/cart.test.js <<'X'
import test from "node:test";
import assert from "node:assert/strict";
import { Cart } from "../src/cart.js";
import { format } from "../src/money.js";

test("an empty cart costs nothing", () => assert.equal(new Cart().total, 0));
test("quantities multiply", () => assert.equal(new Cart().add("pen", 2, 3).total, 600));
test("three books at 19.99", () => {
  assert.equal(format(new Cart().add("book", 19.99, 3).total), "59.97 EUR");
});
X
cat > test/lists.test.js <<'X'
import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync } from "node:fs";

for (const file of readdirSync(new URL("../src", import.meta.url))) {
  const m = await import(`../src/${file}`);
  const list = Object.entries(m).find(([name]) => name.endsWith("List"))?.[1];
  if (list) test(`${file} respects the limit`, () => assert.equal(list([1, 2, 3], { limit: 2 }).length, 2));
}
X
commit 14 Priya "first version of the shop"

n=13
for m in address catalog coupon customer invoice mailer; do
	sed -i.bak "s/limit: 20/limit: 50/" src/$m.js && rm src/$m.js.bak
	commit $n Tom "longer pages in $m"
	n=$((n - 1))
done
for m in order search session shipping; do
	printf '\nexport const %sCount = (items) => items.length;\n' $m >> src/$m.js
	commit $n Priya "count $m entries"
	n=$((n - 1))
done

# The accident: a tidy-up across the project that also swaps round for floor.
for m in address catalog coupon customer invoice order search session shipping stock tax; do
	sed -i.bak 's/"unknown"/"(no name)"/; s/strict: false/strict: true/' src/$m.js && rm src/$m.js.bak
done
sed -i.bak 's/Math.round(amount \* 100)/Math.floor(amount * 100)/; s/^\/\/ Amounts.*/\/\/ All amounts are integers, in cents./' src/money.js && rm src/money.js.bak
sed -i.bak 's/(sum, i) => sum + i.cents \* i.quantity/(total, item) => total + item.cents * item.quantity/' src/cart.js && rm src/cart.js.bak
commit 3 Tom "code style pass"

for m in stock tax mailer catalog; do
	printf '\nexport const is%s = (x) => x?.kind === "%s";\n' $m $m >> src/$m.js
	commit 2 Priya "type check for $m"
done
for m in invoice coupon customer; do
	printf '\nexport const sort%s = (items) => [...items].sort();\n' $m >> src/$m.js
	commit 1 Tom "sortable $m list"
done
echo "Run npm test before you push." > README.md
sed -i.bak 's/limit: 50/limit: 25/' src/address.js src/catalog.js && rm src/*.bak

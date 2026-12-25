package shell

import (
	"slices"
	"strings"
	"testing"
)

func TestWords(t *testing.T) {
	for in, want := range map[string][]string{
		`npm test`:             {"npm", "test"},
		`pytest -k "a or b" x`: {"pytest", "-k", "a or b", "x"},
		`pytest -k 'a or b'`:   {"pytest", "-k", "a or b"},
		`echo a\ b ""`:         {"echo", "a b", ""},
		`  go   test ./...  `:  {"go", "test", "./..."},
		`x "say \"hi\" \n"`:    {"x", `say "hi" \n`},
	} {
		if got, ok := Words(in); !ok || !slices.Equal(got, want) {
			t.Errorf("Words(%q) = %q %v", in, got, ok)
		}
	}
	for _, in := range []string{`a | b`, `a && b`, `echo $X`, `a "$X"`, `ls *.go`, `a 'b`, `a > f`, "a `b`"} {
		if got, ok := Words(in); ok {
			t.Errorf("Words(%q) = %q, want ok=false", in, got)
		}
	}
}

func TestJoinRoundTrips(t *testing.T) {
	for _, args := range [][]string{{"npm", "test"}, {"a b", "it's", "$X", ""}, {"--x=a|b"}} {
		if got, ok := Words(Join(args)); !ok || !slices.Equal(got, args) {
			t.Errorf("%q -> %q -> %q", args, Join(args), got)
		}
	}
}

func TestWorth(t *testing.T) {
	for in, want := range map[string]bool{
		"npm test": true, "CI=1 npm test": true, "./run.sh": true, "make": true, "node x.js": true, "docker compose up -d": true,
		"cd ..": false, "git status": false, "vim x": false, " npm test": false, "node": false, "python3": false,
		"docker logs x": false, "": false, "/bin/ls": false, "FOO=1": false,
	} {
		if Worth(in) != want {
			t.Errorf("Worth(%q) = %v", in, !want)
		}
	}
}

func TestRisky(t *testing.T) {
	for in, want := range map[string]bool{
		"npm run deploy": true, "npm publish": true, "terraform apply": true, "make db:migrate": true, "cargo publish": true, "rm -rf x": true,
		"npm test": false, "go test ./...": false, "make format": false, "pytest tests/test_pushing.py": false, "npm run build": false,
		"cargo test --release": false, "swift test -c release": false, "cmake --build . --config Release": false,
		"pytest tests/test_migrations.py": false, "npm run release": true, "npm run test:push": false, "make test && make deploy": true,
	} {
		if Risky(in) != want {
			t.Errorf("Risky(%q) = %v", in, !want)
		}
	}
}

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		`API_KEY=abc npm test`:                 `API_KEY=*** npm test`,
		`GITHUB_TOKEN="a b" npm test`:          `GITHUB_TOKEN=*** npm test`,
		`x --password hunter2 -v`:              `x --password *** -v`,
		`x --api-key=k`:                        `x --api-key=***`,
		`x postgres://u:pw@h/db`:               `x postgres://u:***@h/db`,
		`x -H "Authorization: Bearer abc.def"`: `x -H "Authorization: Bearer ***"`,
		`PORT=3000 npm test -- --watch=false`:  `PORT=3000 npm test -- --watch=false`,
		// Secrets with spaces and quotes in them.
		`env "API_TOKEN=it's b" x`:               `env "API_TOKEN=***" x`,
		`env 'API_TOKEN=a "b' x`:                 `env 'API_TOKEN=***' x`,
		`TOKEN="a\" b" x`:                        `TOKEN=*** x`,
		`TOKEN=a"b c"'d e'f x`:                   `TOKEN=*** x`,
		`x --password 'it'\''s it' y`:            `x --password *** y`,
		`x --password="a b" y`:                   `x --password=*** y`,
		`set "TOKEN=C:\a b\" & x`:                `set "TOKEN=***" & x`,
		`x -H "X-Api-Key: a b" y`:                `x -H "X-Api-Key: ***" y`,
		`curl -sH "X-Api-Key: a b" y`:            `curl -sH "X-Api-Key: ***" y`,
		`x -path "auth: a b"`:                    `x -path "auth: a b"`,
		`x --header='Authorization: Basic a=='`:  `x --header='Authorization: Basic ***'`,
		`x -d '{"user":"u","password": "a b"}'`:  `x -d '{"user":"u","password": ***}'`,
		`x -d "{\"token\":\"a b\",\"n\":1}"`:     `x -d "{\"token\":***,\"n\":1}"`,
		`jest -t "auth: logs in" "token expiry"`: `jest -t "auth: logs in" "token expiry"`,
	} {
		got, changed := Mask(in)
		if got != want || changed != (in != want) {
			t.Errorf("Mask(%q) = %q %v", in, got, changed)
		}
	}
}

func TestMaskWhateverTheQuotes(t *testing.T) {
	odd := []string{"", " ", "'", `"`, `\`, `\"`, "$", ";", "`", "''", "-", "=", "{"}
	for _, a := range odd {
		for _, b := range odd {
			for _, c := range odd {
				secret := a + "hunter" + b + "hunter" + c + "hunter"
				for _, args := range [][]string{{"env", "API_TOKEN=" + secret, "x"}, {"x", "--password", secret}, {"x", "--password=" + secret}, {"x", "-H", "X-Api-Key: " + secret}} {
					if args[1] == "--password" && a == "-" {
						continue // looks like the next option
					}
					if m, _ := Mask(Join(args)); strings.Contains(m, "hunter") {
						t.Errorf("%s\n-> %s", Join(args), m)
					}
				}
			}
		}
	}
}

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
		if got, ok := words(in, false); !ok || !slices.Equal(got, want) {
			t.Errorf("words(%q) = %q %v", in, got, ok)
		}
	}
	for _, in := range []string{`a | b`, `a && b`, `echo $X`, `a "$X"`, `ls *.go`, `a 'b`, `a > f`, "a `b`"} {
		if got, ok := words(in, false); ok {
			t.Errorf("words(%q) = %q, want ok=false", in, got)
		}
	}
}

func TestWordsOnWindows(t *testing.T) {
	for in, want := range map[string][]string{
		`npm test`:                    {"npm", "test"},
		`.\run.cmd src\a.js`:          {`.\run.cmd`, `src\a.js`},
		`"C:\my app\" 'it''s' "a""b"`: {`C:\my app\`, "it's", `a"b`},
	} {
		if got, ok := words(in, true); !ok || !slices.Equal(got, want) {
			t.Errorf("words(%q) = %q %v", in, got, ok)
		}
	}
	// PowerShell makes a list of a,b and Command Prompt replaces %X%.
	for _, in := range []string{`a | b`, `x a,b`, `x %X%`, `x "%X%"`, `x "$env:X"`, `x @y`, `a ^& b`, `"a`} {
		if got, ok := words(in, true); ok {
			t.Errorf("words(%q) = %q, want ok=false", in, got)
		}
	}
}

func TestJoinRoundTrips(t *testing.T) {
	for _, args := range [][]string{{"npm", "test"}, {"a b", "it's", "$X", ""}, {"--x=a|b"}, {`c:\a b\`, `"`, "%X%", "a,b", `it's "$X"`}} {
		for _, windows := range []bool{false, true} {
			if got, ok := words(join(args, windows), windows); !ok || !slices.Equal(got, args) {
				t.Errorf("%q -> %q -> %q", args, join(args, windows), got)
			}
		}
	}
	// Works in Command Prompt as well, where ' means nothing.
	if got := join([]string{"pytest", "-k", "a or b", `.\x`}, true); got != `pytest -k "a or b" .\x` {
		t.Error(got)
	}
}

func TestWorth(t *testing.T) {
	for in, want := range map[string]bool{
		"npm test": true, "CI=1 npm test": true, "./run.sh": true, "make": true, "node x.js": true, "docker compose up -d": true,
		"cd ..": false, "git status": false, "vim x": false, " npm test": false, "node": false, "python3": false,
		"docker logs x": false, "": false, "/bin/ls": false, "FOO=1": false,
		`.\Run-Tests.ps1`: true, `$env:CI = "1"; npm test`: true, "Invoke-Pester": true, `& '.\x' y`: true, "golangci-lint run": true,
		"Get-ChildItem": false, "Remove-Item x": false, "cd..": false, `cd\`: false, "DIR": false, `C:\Git\cmd\git.exe status`: false,
		"$x = 5": false, "$LASTEXITCODE": false, "$CMD test": true, `$env:CI = "1"`: false, "cls": false, "powershell": false,
		"setx TOKEN x": false, `[Environment]::SetEnvironmentVariable("TOKEN", "x")`: false,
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
		"Remove-Item x": true, "npm test; del x": true,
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
		`env "API_TOKEN=it's b" npm test`:      `env "API_TOKEN=***" npm test`,
		`set "DB_PASSWORD=a b" && npm test`:    `set "DB_PASSWORD=***" && npm test`,
		`env 'API_TOKEN=a "b' npm test`:        `env 'API_TOKEN=***' npm test`,
		`x --api-key=k`:                        `x --api-key=***`,
		`x postgres://u:pw@h/db`:               `x postgres://u:***@h/db`,
		`x -H "Authorization: Bearer abc.def"`: `x -H "Authorization: Bearer ***"`,
		`PORT=3000 npm test -- --watch=false`:  `PORT=3000 npm test -- --watch=false`,
		`$env:API_TOKEN = "a b"; npm test`:     `$env:API_TOKEN = ***; npm test`,
		`${env:MY-SECRET}='x'; npm test`:       `${env:MY-SECRET}=***; npm test`,
		`$password = 'x'; y $password`:         `$password = ***; y $password`,
		`set DB_PASSWORD=x&& npm test`:         `set DB_PASSWORD=*** npm test`,
		`x -Token:abc -Password "a b"`:         `x -Token:*** -Password ***`,
		`ConvertTo-SecureString "a" -Force`:    `ConvertTo-SecureString *** -Force`,
		`ConvertTo-SecureString -String a`:     `ConvertTo-SecureString -String ***`,
		`$env:TOKEN='it''s'; npm test`:         `$env:TOKEN=*** npm test`,
		"$env:TOKEN=\"a`\"b\"; npm test":       `$env:TOKEN=*** npm test`,
		`$env:CI = "1"; npm test`:              `$env:CI = "1"; npm test`,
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

func TestScript(t *testing.T) {
	for name, want := range map[string]string{"bash": `'/a b/it'\''s'`, "fish": `'/a b/it\'s'`, "powershell": `'/a b/it''s'`, "pwsh": `'/a b/it''s'`} {
		s, ok := Script(name, "/a b/it's")
		if !ok || !strings.Contains(s, want) || strings.Contains(s, "@WYNOT@") {
			t.Errorf("%s: %v\n%s", name, ok, s)
		}
	}
	if s, _ := Script("powershell", `C:\Niccolò\😀.exe`); !strings.Contains(s, `('C:\Niccol'+[char]242+'\'+[char]55357+''+[char]56832+'.exe'), `) {
		t.Error(s)
	}
	if _, ok := Script("tcsh", "x"); ok {
		t.Error("a hook for tcsh")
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

package migrate

import "testing"

func TestSplit(t *testing.T) {
	src := `-- comment; not a split
CREATE TABLE a (x TEXT DEFAULT 'a;b');
CREATE TRIGGER t AFTER INSERT ON a BEGIN UPDATE a SET x = 'y'; END;
/* block; */ INSERT INTO a VALUES ("q;q");`
	got := SplitStatements(src)
	if len(got) != 3 {
		t.Fatalf("got %d statements: %q", len(got), got)
	}
	up, down := ParseSQL("-- Up\nCREATE TABLE x (id INT);\n-- Down\nDROP TABLE x;")
	if up != "CREATE TABLE x (id INT);" || down != "DROP TABLE x;" {
		t.Fatalf("sections: %q %q", up, down)
	}
}

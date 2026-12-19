package wyze

import "testing"

func TestParsePTZPosition(t *testing.T) {
	position, err := parsePTZPosition([]byte{
		0x00, 0x00, 0xF6, 0xFF,
		0x2A,
		0xCE, 0xFF,
	})
	if err != nil {
		t.Fatal(err)
	}
	if position.RawField != 0xFFF60000 || position.X != -50 || position.Y != 42 {
		t.Fatalf("position = %+v", position)
	}
}

func TestParsePTZPositionShort(t *testing.T) {
	if _, err := parsePTZPosition(make([]byte, 6)); err == nil {
		t.Fatal("expected short-response error")
	}
}

func TestPositionWithoutConnection(t *testing.T) {
	if _, err := new(Client).Position(); err == nil {
		t.Fatal("expected connection error")
	}
}

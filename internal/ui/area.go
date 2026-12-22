package ui

// area is a rectangle on screen.
type area struct{ X, Y, W, H int }

func (a area) right() int  { return a.X + a.W }
func (a area) bottom() int { return a.Y + a.H }

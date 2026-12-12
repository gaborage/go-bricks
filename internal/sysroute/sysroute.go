// Package sysroute holds the token that keeps the app's system-route seam inside this module.
package sysroute

// Token is the first parameter of RegisterSystemRoutes. A method name alone would let any
// consumer module satisfy the seam by accident and have the framework place its routes on the
// sys listener, which has no tenant seat and no global middleware. A package outside this
// module cannot import internal/, so no method it declares takes a Token by accident, and it
// cannot mint one: the zero value, which Go still lets it write without naming the type, is
// refused by the receiver.
type Token struct{ minted bool }

// Mint returns the token the framework passes when it calls RegisterSystemRoutes.
func Mint() Token { return Token{minted: true} }

// Minted reports whether Mint made t.
func (t Token) Minted() bool { return t.minted }

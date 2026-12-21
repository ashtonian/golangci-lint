// Package stmtlint holds the analyzers for Go statement readability rules: work is assigned on its own line before
// an if or switch branches on it, a return names what it returns, and an existing value is
// returned directly.
//
//   - headerinit reports an init clause in an if or switch header.
//   - condcall reports a call or channel receive in an if condition or switch tag, other
//     than a call to a predicate (a function returning bool), len, cap, a conversion or a
//     call the compiler evaluates.
//   - returnexpr reports a returned operand other than a name, a field read, the variable
//     a name points to (*p), a basic literal, an empty composite literal (T{}), a constant expression or a value that
//     holds a lock, which vet's copylocks reports when it is returned through a variable.
//   - returnvar reports the converse: a variable declared from such a value only for a
//     return after it to read, where returning the value can't return something else.
//
// [Analyzers] builds them for a [Rules] selection. They share one planner, which plans
// every selected rule's fixes for a package together: a fix that needs a variable an
// earlier fix declares assigns it instead of declaring its own, and the fixes that share
// it are combined into one, attached to each of their diagnostics. An untyped value
// moved onto its own line is declared with the type it had in place. A condition whose
// call runs only under && or || is assigned whole, so the call runs exactly as before. A
// hoisted name that can't land in the block moves under a fresh one, which every use in
// the statement takes. An else-if's lines go at the top of a new else block around it.
//
// A fix is offered wherever moving the code onto its own line cannot change what the
// program does or what its identifiers refer to. Elsewhere the diagnostic says why it has
// none: no free name, a goto that would jump over the declaration, a call
// after a lock-holding value that stays, or code inside text another fix moves or a name
// another fix renames, which the next run fixes.
package stmtlint

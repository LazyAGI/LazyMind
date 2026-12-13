from __future__ import annotations

from lazyllm.tools import fc_register

import math

from lazyllm.tools.agent import ToolExecutionError
from pydantic import StrictFloat, StrictInt

from lazymind.chat.engine.tools.infra import (
    safe_evaluate_expression,
)

_MAX_MATRIX_DIMENSION = 8
_MAX_MATRIX_POWER = 64


def format_calculation_result(value: int | float) -> str:
    if isinstance(value, float) and value.is_integer():
        return str(int(value))
    text = format(value, '.12g')
    if 'e' in text or 'E' in text:
        return text
    if '.' in text:
        return text.rstrip('0').rstrip('.') or '0'
    return text


def _calculate(expression):
    value = safe_evaluate_expression(str(expression or '').strip())
    if type(value) not in (int, float):
        raise ValueError('expression did not evaluate to a number')
    if isinstance(value, float) and not math.isfinite(value):
        raise ValueError('expression result is not a finite number')
    return format_calculation_result(value)


def _validate_matrix(matrix: list[list[float]]) -> None:
    if not isinstance(matrix, list) or not 1 <= len(matrix) <= _MAX_MATRIX_DIMENSION:
        raise ValueError('A matrix must have 1 to 8 rows.')
    if any(not isinstance(row, list) or not 1 <= len(row) <= _MAX_MATRIX_DIMENSION for row in matrix):
        raise ValueError('Each matrix row must have 1 to 8 entries.')
    if any(len(row) != len(matrix[0]) for row in matrix):
        raise ValueError('All matrix rows must have the same length.')
    if any(type(value) not in (int, float) or not math.isfinite(value) for row in matrix for value in row):
        raise ValueError('Matrix entries and results must be finite numbers.')


def _matrix_product(left, right):
    if len(left[0]) != len(right):
        raise ValueError('The left column count must equal the right row count.')
    columns = list(zip(*right))
    result = [[math.fsum(a * b for a, b in zip(row, column)) for column in columns] for row in left]
    _validate_matrix(result)
    return result


def _matrix_summary(matrix, multiply_by, power):
    _validate_matrix(matrix)
    if multiply_by is not None and power is not None:
        raise ValueError('Use either multiply_by or power.')
    if multiply_by is not None:
        _validate_matrix(multiply_by)
        matrix = _matrix_product(matrix, multiply_by)
    if power is not None:
        size = len(matrix)
        if size != len(matrix[0]) or type(power) is not int or not 0 <= power <= _MAX_MATRIX_POWER:
            raise ValueError('A matrix power requires a square matrix and an integer exponent from 0 to 64.')
        base = matrix
        matrix = [[int(row == column) for column in range(size)] for row in range(size)]
        for _ in range(power):
            matrix = _matrix_product(matrix, base)
    columns = list(zip(*matrix))
    return {
        'matrix': matrix,
        'row_sums': [math.fsum(row) for row in matrix],
        'column_sums': [math.fsum(column) for column in columns],
        'max_absolute_row_sum': max(math.fsum(map(abs, row)) for row in matrix),
        'max_absolute_column_sum': max(math.fsum(map(abs, column)) for column in columns),
    }


@fc_register(host_file='NONE')
def calculator(expression: str = '', expressions: list[str] | None = None, *,
               matrix: list[list[StrictFloat]] | None = None,
               multiply_by: list[list[StrictFloat]] | None = None, power: StrictInt | None = None) -> str | dict:
    """Evaluate a mathematical expression safely.

    Use this tool for numeric calculations, unit conversions, percentages, and
    formula evaluation. Only arithmetic operators and a fixed set of math
    functions are allowed; arbitrary Python code is rejected.

    Args:
        expression: A math expression such as (12 * 13) / 6, sqrt(2),
            sin(pi / 4), or 2 ** 10. Supported operators are +,
            -, *, /, //, %, and **. Supported
            functions include sqrt, sin, cos, tan, log,
            log10, exp, pow, ceil, floor, fabs,
            factorial, min, max, abs, and round. Constants
            pi, e, and tau are available.
        expressions: Up to 32 independent math expressions to compare or check together.
            Use this instead of expression. Assignments and tuple expressions are not supported.
        matrix: Numeric matrix as rows (up to 8 by 8). Use instead of scalar expressions.
        multiply_by: Optional right-hand matrix. A column vector is [[v1], [v2], ...].
        power: Optional number of times to multiply a square matrix, from 0 to 64.
            Use either multiply_by or power. Omit both to inspect the input matrix.

    Returns:
        The scalar result for expression, or results in input order with a value or error for each item.
        For matrix input, returns the resulting matrix, signed row and column sums, and maximum
        absolute row and column sums.
    """
    if matrix is not None or multiply_by is not None or power is not None:
        if expression or expressions is not None or matrix is None:
            raise ToolExecutionError('Provide matrix without scalar expressions.')
        try:
            return _matrix_summary(matrix, multiply_by, power)
        except (ValueError, OverflowError) as exc:
            raise ToolExecutionError(str(exc)) from exc
    if expressions is not None:
        if expression:
            raise ToolExecutionError('Use either expression or expressions.')
        if not isinstance(expressions, list) or not 1 <= len(expressions) <= 32:
            raise ToolExecutionError('expressions must contain 1 to 32 independent expressions.')
        results = []
        for item in expressions:
            try:
                results.append({'value': _calculate(item)})
            except ValueError as exc:
                results.append({'error': str(exc)})
        return {'results': results}
    try:
        return _calculate(expression)
    except ValueError as exc:
        raise ToolExecutionError(str(exc)) from exc
